// Command nakama-room hosts and joins rooms: private game servers that
// friends reach with a code, and that work without any other server (see
// package room). The games start it and read what it prints, a JSON object
// a line:
//
//	nakama-room host [-hide=false] [-name NAME] [-kind KIND]
//	nakama-room join CODE [-hide=false]
//	nakama-room licenses
//	nakama-room relay [-name NAME] [-account ID] [-old-keys ask|remove|keep]
//
// relay puts a relay of the player's own on their Cloudflare account
// (room.RelaySetup): it reads a Cloudflare API token, a line on standard
// input, and prints its steps, and at last "done" with the relay's address
// (or "failed"). The token goes to Cloudflare alone. When it was set up
// before, it asks whether to remove the keys that it no longer uses:
// {"event":"ask","ask":"old_keys","count":N}, and reads the answer, a line:
// "remove" (or "yes"), or anything else (or none) to keep them.
//
// It ends when its standard input does, so that it never outlives the game
// that started it.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/room"
	"github.com/ikemen-engine/Ikemen-GO/nakama/room/server"
	"github.com/ikemen-engine/Ikemen-GO/src/portmap"
)

// about is what a room tells its guests.
type about struct {
	Version int    `json:"v"`
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Key     string `json:"key"`
	Type    string `json:"type,omitempty"` // lobby, tournament or server
	Game    string `json:"game,omitempty"`
}

//go:embed NOTICES.txt
var notices string

func main() {
	flags := flag.NewFlagSet("nakama-room", flag.ExitOnError)
	name := flags.String("name", "", "the room's name")
	kind := flags.String("kind", "", "the game it is for: ikemen, mgba or melonds")
	what := flags.String("type", "server", "what the room is for: lobby, tournament or server")
	game := flags.String("game", "", "the game's name")
	port := flags.Int("port", 0, "the UDP port")
	relays := flags.String("relays", "", "the relays to meet at (wss://..., comma separated; everyone in the room needs one in common), or none")
	stun := flags.String("stun", "", "the STUN servers (comma separated), or none")
	nodes := flags.String("yggdrasil", "", "the Yggdrasil nodes to go by when there is no direct way (tls://..., comma separated), or none")
	turn := flags.String("turn", "", "where to get passwords for the TURN server (https://...), or none")
	hide := flags.Bool("hide", true, "never connect directly over the internet, so that nobody in the room can find this computer's address; -hide=false has less delay")
	private := flags.Bool("private", false, "use private addresses from the relays (for tests)")
	noLAN := flags.Bool("no-lan", false, "do not look on the local network")
	noRouter := flags.Bool("no-router", false, "do not ask the router for a port")
	verbose := flags.Bool("verbose", false, "log to standard error")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "nakama-room host [options], or nakama-room join CODE [options]")
		flags.PrintDefaults()
	}
	if len(os.Args) < 2 {
		flags.Usage()
		os.Exit(2)
	}
	command, args := os.Args[1], os.Args[2:]
	if command == "licenses" {
		fmt.Print(notices)
		return
	}
	if command == "relay" {
		os.Exit(relay(args))
	}
	code := ""
	if command == "join" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		code, args = args[0], args[1:]
	}
	_ = flags.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		stop()
	}()

	var mu sync.Mutex
	say := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(os.Stdout).Encode(v)
	}
	c := room.Config{Port: *port, Private: *private, NoLAN: *noLAN, Hide: *hide, Turn: *turn, OnEvent: func(e room.Event) { say(e) }}
	for text, list := range map[*string]*[]string{relays: &c.Relays, stun: &c.STUN, nodes: &c.YggdrasilPeers} {
		if *text == "none" {
			*list = []string{}
		} else if *text != "" {
			*list = strings.Split(*text, ",")
		}
	}

	if command != "host" && command != "join" {
		flags.Usage()
		os.Exit(2)
	}
	var err error
	if c.Match, err = room.NewMatch(); err != nil {
		say(room.Event{Event: "failed", Text: "The matches' port cannot be opened."})
		os.Exit(1)
	}
	switch command {
	case "host":
		if !*noRouter {
			c.MapPort = mapPort
		}
		err = host(ctx, c, say, about{1, *name, *kind, "", *what, *game}, *verbose)
	case "join":
		err = room.Join(ctx, code, c)
	}
	if err != nil {
		text := err.Error()
		if text != "" {
			text = strings.ToUpper(text[:1]) + text[1:] + "." // players read it
		}
		say(room.Event{Event: "failed", Text: text})
		os.Exit(1)
	}
}

func mapPort(ctx context.Context, port int) (external netip.AddrPort, release func(), err error) {
	m, err := portmap.Map(ctx, port, portmap.Options{Description: "Nakama room", Lifetime: 20 * time.Minute})
	if err != nil {
		return external, nil, err
	}
	if ip := m.ExternalIP; ip != nil && (ip.IsPrivate() || !ip.IsGlobalUnicast() || ip[len(ip)-4] == 100 && ip[len(ip)-3]&0xc0 == 64) {
		_ = m.Close() // another router in front of it
		return external, nil, errors.New("the router has no public address")
	}
	ip, _ := netip.AddrFromSlice(m.ExternalIP)
	return netip.AddrPortFrom(ip.Unmap(), uint16(m.ExternalPort)), func() { _ = m.Close() }, nil
}

func short(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	return s
}

func host(ctx context.Context, c room.Config, say func(any), a about, verbose bool) error {
	roomKey, code, err := room.NewRoom()
	if err != nil {
		return err
	}
	a.Name, a.Game = short(a.Name), short(a.Game)
	if a.Name == "" {
		a.Name = "Room"
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	a.Key = hex.EncodeToString(b)
	o := server.Options{Key: a.Key, Title: a.Name}
	if a.Kind != "" {
		o.Kinds = []string{a.Kind}
	}
	if verbose {
		o.Logf = func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }
	}
	s, err := server.New(o)
	if err != nil {
		return err
	}
	defer s.Close()
	// The host's own game comes in here; the guests through the room.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	go func() { _ = s.Serve(l) }()
	if c.Info, err = json.Marshal(a); err != nil {
		return err
	}
	say(room.Event{Event: "hosting", Code: code, Address: l.Addr().String(), Match: c.Match.Server(), Info: c.Info})
	return room.Host(ctx, roomKey, s.Take, c)
}

// relay sets up a relay of the player's own.
func relay(args []string) int {
	flags := flag.NewFlagSet("nakama-room relay", flag.ExitOnError)
	name := flags.String("name", "", "the relay's name at Cloudflare (nakama-room-relay)")
	account := flags.String("account", "", "the Cloudflare account's ID (the token's first)")
	old := flags.String("old-keys", "ask", "when it was set up before, whether to remove the keys that it no longer uses: ask, remove or keep")
	_ = flags.Parse(args)
	say := func(v map[string]any) { _ = json.NewEncoder(os.Stdout).Encode(v) }
	in := bufio.NewReader(io.LimitReader(os.Stdin, 4096))
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		say(map[string]any{"event": "failed", "text": "No token was given."})
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := room.RelaySetup{Token: line, Name: *name, Account: *account, Say: func(step string) { say(map[string]any{"event": "step", "text": step}) }}
	switch *old {
	case "remove":
		s.OldKeys = func(int) bool { return true }
	case "ask":
		s.OldKeys = func(n int) bool {
			say(map[string]any{"event": "ask", "ask": "old_keys", "count": n, "text": fmt.Sprintf(
				"Your relay no longer uses %d older key(s) for Cloudflare's TURN server. Remove them? Matches going through your relay right now may be cut off. Kept, they do no harm, but the passwords made with them work for up to a day, and the relay cannot stop them.", n)})
			answer, _ := in.ReadString('\n')
			switch strings.ToLower(strings.TrimSpace(answer)) {
			case "remove", "yes", "y":
				return true
			}
			return false
		}
	}
	url, ready, err := s.Run(ctx)
	if err != nil {
		text := err.Error()
		text = strings.ToUpper(text[:1]) + text[1:]
		if !strings.ContainsAny(text[len(text)-1:], ".?!") {
			text += "." // players read it
		}
		say(map[string]any{"event": "failed", "text": text})
		return 1
	}
	say(map[string]any{"event": "done", "url": url, "ready": ready})
	return 0
}
