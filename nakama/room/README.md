# Friends' rooms

A *room* is a private game server that one player opens on their own computer and friends enter with a code. It needs no other server, so it works while the game's own servers are down. IKEMEN GO, the mGBA and melonDS forks and the Nakama Matchmaker launcher all have rooms, through the program `nakama-room`, which comes with each of them.

## For players

| Program | Where |
|---|---|
| IKEMEN GO | ONLINE SERVER in the title menu; or PLAY WITH FRIENDS in the server choice before an online mode, where the screenpack shows one (`serverpicker.popup`) |
| mGBA | Tools > Play with friends |
| melonDS | System > Multiplayer > Play with friends |
| Nakama Matchmaker | Play with friends, at the top |

1. **The host** opens a room as a *lobby* (one game, which friends join at once) or as a *temporary server* (in the server list until the host closes it). IKEMEN GO also has *tournament* rooms.
2. The host gives the code, such as `ABCD-EFGH-JKMN-PQRS`, to their friends.
3. **Each friend** chooses Join and enters the code. Letters in either case, with or without the dashes; O counts as 0, and I and L as 1.

The room lasts until the host closes it or quits. A match in it ends then too.

**If friends cannot find or reach the room:** the host should close it, open it again and send the new code. Rooms need an Internet connection; players on the same local network find each other without one.

**Your IP address.** *Hide my IP address* is on unless you turn it off. Then nobody in the room can find your address: everything goes through other computers on the way, whose owners cannot read it. That takes longer, so online matches have more delay. With friends you trust, everyone can turn it off and open or join the room again, to connect directly, which is best for rollback.

Either way, games show a made-up IP address for each player, as Radmin or Hamachi do, and a new one for every match. With hiding off, someone in the room who knows how to watch their own network can still find your real one, as with Radmin and Hamachi.

**A community's own relay.** Players who hide their IP address go through Cloudflare's relay, which everyone shares; it is free up to a limit each month, and when that is used up they go a slower way (Yggdrasil) until the next month. A community that plays a lot can have a relay of its own, free, in about five minutes: *Your community's own relay...* in Play with friends (COMMUNITY RELAY in IKEMEN GO) shows the steps. The player makes a Cloudflare account and one API token, and pastes the token; the program puts the relay on their account. From then on their rooms, and the guests who come into them, use it. The program asks a player who hosts a temporary server (or tournament) whether they want one, until they say *Not now*, and everyone in a room once the shared relay is full.

**The quickest way.** The game's packets take whichever way has the lowest ping, measured all along: directly, or through Cloudflare when that is quicker, as it can be for players far apart whose internet route is poor. Players do not need to do anything.

**"Slower connection."** When two players cannot connect directly, the one whose side it comes from is told so, and why: they hide their IP address, or their router or network does not let others in. The other player is not told. If neither side finds the reason, both are.

**Safety.** Friends in a room reach its game server and nothing else on the host's computer or network. Give the code only to people you trust: whoever has it can enter, and the host cannot yet remove one person from a room, only close it.

## How it works

- **The connection** is [WireGuard](https://www.wireguard.com/)'s protocol, inside `nakama-room` ([wireguard-go](https://github.com/tailscale/wireguard-go) over [gVisor](https://gvisor.dev/)'s network stack). It installs no VPN, adds no network adapter and needs no administrator rights. The host's side opens one thing to guests, the room's game server; the guest's side opens one local port to the game. (WireGuard is a registered trademark of Jason A. Donenfeld; this project is not affiliated with or endorsed by WireGuard.)
- **The code** is the first 80 bits of the SHA-256 of the host's public key, new for each room. Guests check the key they meet against it, so nobody else can pose as the host. The keys that find and open the room come from the code.
- **Finding each other:** by sealed notes through public [Nostr](https://nostr.com/) relays, which pass them on without keeping them, and broadcasts on the local network. A relay sees the address of whoever connects to it, as any web site does, and noise; it cannot read the notes or tell which room they are for. Nothing is published, on BitTorrent or elsewhere.
- **The way between two players**, best first:
  1. the local network;
  2. directly, through a port that UPnP, NAT-PMP or PCP opens on a router, or by both sides punching through (STUN);
  3. by [Cloudflare's TURN service](https://developers.cloudflare.com/realtime/turn/) (`turn.go`), which lends a player an address near them. It needs a small service that gives out passwords ([cloudflare/](cloudflare/README.md)), whose address is `defaultTurn`; when it or Cloudflare does not answer, the program goes on to the next;
  4. by [Yggdrasil](https://yggdrasil-network.github.io/), a network of volunteers' computers.

  Of the ways that work, the packets take the one with the shortest round trip (`probe.go`): a guest measures each way to the host, and the guest with the lower number each way to another guest, with small sealed probes, every second at first and every five seconds after, and moves to a way that is clearly quicker (by 4 ms and 5%; a relay counts 3 ms longer, Yggdrasil 15 ms, as they are somebody else's). The other side follows where the packets come from. A player whose direct way takes longer than 30 ms also gets an address at Cloudflare, since for players far apart its network can be quicker than the internet between their homes; one whose direct way is quicker gets none. A relay taken because it is quicker is not reported as slowness. `far_test.go` plays it out with players at different distances. Guests meet each other in the same way, not through the host.
- **A community's own relay** (`relaysetup.go`): `nakama-room relay` reads a Cloudflare API token (Workers Scripts Edit, Cloudflare Realtime Edit, Account Analytics Read) and, through Cloudflare's API, makes a TURN key, uploads [the service](cloudflare/README.md) as a Worker with the key and the token as its secrets, gives it a workers.dev address and waits until it answers. Set up again, it makes a new key, and asks whether to remove the old ones of the same name, which the relay no longer uses: removed, the matches that use them now may be cut off; kept, the passwords made with them work for up to a day, and the relay cannot stop them. A key that it made, when the setup then fails, it removes. The token stays at Cloudflare, as the Worker's secret, to read how much was used; the programs keep only the address. A host whose `-turn` is not the shared service gets a password from it for each guest, and sends it to that guest in a sealed note of its own, so the guests' traffic counts on the community's account, not the shared one; a guest waits up to three seconds for it. The community's account sees how much each password used and in which Cloudflare city, not players' addresses. When the shared service has no passwords left this month, the program says so (`relay`, `cause` `full`).
- **Hiding** (`-hide`, on by default): nothing goes to or comes from another player's address on the Internet; only the local network, and ways 3 and 4. The others in the room see an address that Cloudflare lends, or a key in Yggdrasil. Cloudflare sees the player's address; so does the one public Yggdrasil node that the program connects to, when Cloudflare cannot be reached. The program passes on nobody else's traffic.
- **Made-up addresses** (`masks.go`): a game sends its match packets to a port of its own computer, with the address of the player they are for in front; that address is the player's number and match, enciphered with a key from the room's code. It means nothing outside the room.
- **The server** (`server/`) speaks the part of Nakama's protocol that the games use, and runs this fork's server modules (`nakama/modules`) for IKEMEN GO. It keeps everything in memory: accounts, chat and tournaments end with the room. Each program signs in to it with an account made for that room alone, which says nothing about the player's account elsewhere.
- **Limits** keep one guest from using up the host's computer: guests per room and per address, messages, accounts, matches and memory. `attack_test.go`, `isolation_test.go` and `server/limits_test.go` test them.

## The program

```
nakama-room host [-hide=false] [-turn URL] [-name NAME] [-kind ikemen|mgba|melonds] [-type lobby|tournament|server] [-game NAME]
nakama-room join CODE [-hide=false] [-turn URL]
nakama-room relay [-name NAME] [-account ID] [-old-keys ask|remove|keep]   (the API token on standard input)
nakama-room licenses
```

It prints a JSON object a line and ends when its standard input does, so it never outlives the program that started it. The event `slow` is for the player: `cause` is `hide`, `router`, `blocked` or `unknown`, or empty once it is over. The events `direct` and `relayed` tell how a guest reaches the host; `relayed` has `by`, `turn` or `yggdrasil`. The event `relay` with `cause` `full` says that the shared relay has no passwords left this month. `relay` prints `step` events (`text`), maybe `ask` (`ask` `old_keys`, `count`), answered with the line `remove` or `yes` on standard input (any other, or none, keeps them), then `done` (`url`, and `ready` once it answers) or `failed` (`text`). `-turn` names the service that gives passwords for Cloudflare's TURN server (`none`: Yggdrasil only); without it, the program uses `defaultTurn` in `turn.go`. The program is Go alone (`CGO_ENABLED=0`):

```
cd nakama/room
CGO_ENABLED=0 go build ./cmd/nakama-room
go test ./...
```

The games look for it beside their own program, then in `lib/` (IKEMEN GO), or `../libexec/` and `../Helpers/` (the others). A copy must come with its notices, which `nakama-room licenses` prints.
