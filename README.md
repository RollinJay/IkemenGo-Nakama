
<p align="center">
  <a href="https://ikemen-engine.github.io/">
    <img src="https://github.com/user-attachments/assets/0dcd7ae1-5c9d-44e1-aa32-9ec4b9ed3952" style="width: 699px; alt="IKEMEN GO Logo"/>
  </a>
</p>

Ikemen GO is an open source fighting game engine that supports resources from the [M.U.G.E.N](https://en.wikipedia.org/wiki/Mugen_(game_engine)) engine, written in Google’s programming language, [Go](https://go.dev/). It is a complete rewrite of a prior engine known simply as Ikemen.

## About this fork
This repository is a fork of Ikemen GO that adds online play through [Nakama](https://heroiclabs.com/nakama/), an open-source game server. Players sign in to a Nakama server and find opponents there; the two players of a match then connect directly to each other and play over that connection. The server handles accounts, matchmaking, lobbies, chat and ratings; it does not run the fights. The rest of this README is upstream's text, apart from one line under [Installing](#installing).

What the fork adds:

- **Online play.** Quick (unranked) and ranked matches found by the server's matchmaker, and lobbies where up to eight players chat and play one-on-one matches in turn, or in round-robin and bracket tournaments. Each player chooses an online name, which lobbies show, and which the fight screen of an online match shows in place of the character's name. Online play through Nakama always uses rollback netcode: each game runs on at once with a guess of the other player's input, and corrects the frames it guessed wrong when the input arrives. Host Game and Join Game are unchanged.
- **Friends' rooms.** A player can open a private lobby, tournament or temporary server on their own computer, which friends enter with a code and which works without any other server: PLAY WITH FRIENDS before an online mode, or the ONLINE SERVER screen. Players' IP addresses are hidden from each other unless they turn that off to connect directly. See [nakama/room/README.md](nakama/room/README.md).
- **Ranked sets.** Ranked players play best-of-N sets (three matches by default), and each set changes their Elo ratings once. Before searching, a player chooses whom to meet: players near their level, or open matching with any ranked player (a near player is never paired outside their range, see [nakama/README.md](nakama/README.md#ranked-matching-scope)). Ratings are classic Elo by default. A server's creator sets the ranking (`IKEMEN_RANKING`, see [nakama/README.md](nakama/README.md#ranking-settings)): a preset, classic Elo, Elo with an upset rule (a player who loses to a much weaker one loses only what any loss between equals costs, the winner still gains the full Elo amount, and ratings slowly rise over time), Glicko-2 (each player also has a rating deviation, so new and returning players move fast) or ladder points (players are ranked by points for wins and losses, with tiers whose floors hold, while matching uses a hidden Elo rating); Elo and Glicko-2 tuning (K, starting rating, provisional K, a floor, a cap per set, RD and volatility); repeat sets against the same opponent counting less; a leaderboard sorted by the rating, a conservative score or the points, which can leave out idle players; the matching windows; the levels players see; tiers (skill classes with divisions, such as Gold II, kept with a buffer, and tiers for the top players), placement sets for new players, and titles for accomplishments (leaderboard rank, wins, streaks, upsets, distinct opponents, tier, recent play), which can be kept for good. Each set records the players' stats for them. `Ikemen_GO -server-check-ranking` checks the settings before a restart. The rules of ranked play (set length, sides, rounds, time, life and the other match rules) are the server's, which its creator sets (`IKEMEN_RANKED_RULES`, see [nakama/README.md](nakama/README.md#ranked-rules)); players' own options never change them. Casual players choose their own rules: before a quick match or hosting a host/join netplay game, a match settings screen sets rounds, time, life, game speed and other match rules (quick matches pair only players whose rules agree, see [nakama/README.md](nakama/README.md#quick-match-rules)); a rule left at Default or Any uses the host's options, and in a lobby its host's rules apply. The server records every set and accepts a result only from that set's two players. When both games claim the same winner, the ratings change; when they disagree, or only one claim comes in time, the set is disputed and the server's moderators (whoever runs it) decide it. They can watch both players' replays of the set, which the server keeps (30 days by default). The server does not replay matches to check them itself.
- **Levels, titles and leaderboards.** Players see a level computed from their rating, on a scale that each server's creator sets: for example, Power level 9,001 for a new player and billions for the best. The server's creator can also name titles for the best players, such as "God of Destruction" for the top ten with 100 or more ranked set wins, which show on the ranked screens. Each game has a leaderboard on the server, which a RANKINGS screen (title menu item `onlinerankings`) shows a page at a time, with each player's tier, the player's next tier, and a HOW RANKING WORKS page with the game's tiers and titles. A ranked search shows the opponent's level and tier once found.
- **Tournaments at a venue.** The online server can run tournaments (single and double elimination, pools then a bracket, Swiss), with sign-up by the players themselves when the organiser allows it, check-in, a best-of per stage and the event's own match rules. A TOURNAMENTS screen (title menu item `onlinetournaments`) lists them and shows an event's sets, standings and rules. The PCs at a venue join an event as setups (USE AS SETUP): the server calls each ready set to a free setup, its two players play it there in local versus under the event's rules, each confirms the result on their own controller, and the setup reports it, keeping the report until the server has it. A venue board shows what is on the setups, what comes next and the latest results, and the organiser runs the event from a TO menu in the game, with vertical menus only. Events can also be played online: the server calls each ready set to its two players' own games, both press READY, and the set is played between them with rollback netcode; both games claim the result, and claims that disagree go to the organiser. The board and the TO menu show each set's live score, and an event can switch sides after every game and let the winner keep their character, online and on setups. Results never change ranked ratings. See [nakama/README.md](nakama/README.md#tournaments-phase-2-setups-calls-and-the-venue-board), [online sets](nakama/README.md#tournaments-phase-3-online-sets) and [nakama/lobby-screenpack.md](nakama/lobby-screenpack.md#tournaments).
- **Ranked results.** After a ranked set, both games wait together, up to 10 seconds, for the server's result, then show who won and the player's level before and after, and a promotion, a new title or a win streak. A game without a final answer keeps sending its claim, after a restart too, until the answer is final or the claim is a day old.
- **Watching and replays.** Lobby members who are not playing can watch the current match a few seconds behind the players, when the lobby allows it. Matches played online with rollback netcode (every match through Nakama) are saved as replay files in `save/replays`, and local versus matches too when an option is on; WATCH MODE > REPLAY plays them.
- **An AI that learns from play.** With *case-based reasoning* (CBR), the game records fights as situations, what the players did in them and how it turned out. A CPU character's own AI plays as usual, and the CBR AI takes over only with moves its own plays have proved better than that AI in the same situation, counting each play only in the situation it was made in, by a margin chosen with the Take-Over Margin setting (Low, Medium or High). It can take over during and after movement too, when a move proved better at the distance the AI walks, runs or jumps to. Now and then (a few times a round at most) it tries a move it has not proved yet. It works with any kind of character AI: a character with an AI of its own keeps playing with it, and one without plays with the engine's AI, as it would without the CBR AI. The CBR AI is based on the original CBR AI for IKEMEN GO by [KDing](https://github.com/KDing0), who makes CBR AIs for many games. It is on by default for CPU opponents in offline fights, off in training, and never active online or in ranked matches. When a player starts an offline mode against CPU opponents (arcade, survival, time attack and the like; not training or watch mode), the game asks whether to fight and to train the CBR AI, unless the CBR AI or the Ask Before Modes setting is off. It learns from offline fights and replays into one file per character in `save/cbr/` and starts empty, so at first CPU characters play as they would without it. It learns moves from people playing the character and from CPU play, including character AIs that change states directly (the most common kind): the game checks each such move at the moment the AI made it, never learns one that only a direct state change could reach, and has the CBR AI test the others by inputting their command (at most a couple of extra test plays a round, until each move is settled) before taking over with them. Moving or renaming a character's folder starts that character over. Settings: Options > Game Settings > CPU Settings > CBR AI Settings, and the `[CBR]` section of `save/config.ini` (described at the top of [`external/mods/cbr.lua`](external/mods/cbr.lua)).
- **Netplay settings in the online menu, and grouped options.** The netplay settings (netcode, ports, rollback frame delay) open from the title menu's network submenu (`menunetwork.netplaysettings`, NETPLAY SETTINGS before its Back) as a screen of their own with Save and Return, and leave Options; a screenpack without a network submenu, or one that hides that item, keeps them in Options. The default Options menu groups related settings in submenus: Game Settings has Rules, CPU Settings (with CBR AI Settings) and Team Settings (with Tag, Simul and Turns), Video Settings puts the window settings first and the border settings in Border Settings, and Input Settings has the on-screen buttons in On-screen Controls (on Android and iOS only). Items are found by name wherever a screenpack puts them; a default item a screenpack leaves out joins the screenpack's own submenu of the same name, and a submenu left with nothing but Back is not shown.
- **MUGEN push, corner and helper rules, opt-in.** A stage, a character or a single move can ask for the push and corner rules of WinMUGEN, MUGEN 1.0 or MUGEN 1.1 (`mugencompat`), and a character or a move for MUGEN's choice of helper when several share an ID, so moves made for those engines, such as MUGEN 1.0 corner steals, work, while content tuned for IKEMEN keeps IKEMEN's rules. See [docs/mugen-compat.md](docs/mugen-compat.md).

Online play needs a Nakama server running this fork's server modules (`nakama/modules`), and a *server profile*, `data/online/servers.json`, that names the server; the profile in this repository is an example for a game to replace. The packages include the modules, an example server configuration and the documentation in `nakama/`. [nakama/hosting.md](nakama/hosting.md) walks a game's developer through running a server for its players, step by step, with **IKEMEN Server Host** (`ikemen-host`, in each release for Windows, macOS and Linux): one program that downloads and runs the server (Nakama, its database and Caddy for HTTPS), guides you through the router and the public name in your browser, writes your game's server profile, builds the zips you share, and lets friends in other regions run approved servers of your game that each player's game finds by itself. (`Ikemen_GO -server-wizard` and `Ikemen_GO -server` also start a Nakama of your own, with keys of its own, its console on that computer only and these modules; you provide its database. The profile's `ranking` field holds the ranking settings, which the wizard asks for (a preset, tiers and levels); `Ikemen_GO -server-check-ranking` checks them, and `Ikemen_GO -server-describe-ranking` prints their fields and presets as JSON for tools. [nakama/hosting.md](nakama/hosting.md#set-up-your-ranking) shows how to set up a server's ranking, with an example for each preset.) A screenpack adds the online menu items (QUICK MATCH (ONLINE), RANKED MATCH (ONLINE) and ONLINE LOBBIES); the default menus do not have them. When the direct connection between two players does not work, the game also tries IPv6, a port the player's router opens (PCP, NAT-PMP or UPnP), and then a relay through the Nakama server, which needs no setting ([nakama/README.md](nakama/README.md#the-connection-ladder)); play across real internet NATs has not been tested yet, only in a simulated NAT lab.

[Nakama Matchmaker](https://github.com/RollinJay/Nakama-Matchmaker) is a launcher for this fork and for the [mGBA](https://github.com/RollinJay/mGBA-Nakama) and [melonDS](https://github.com/RollinJay/melonDS-Nakama) forks, which also play online through Nakama. For an Ikemen GO game, its **Play online** starts this fork signed in as the launcher's player, and its **Leaderboard** shows the game's leaderboard. It can also run a community server, set up with this fork's server modules ([docs/hosting.md](https://github.com/RollinJay/Nakama-Matchmaker/blob/main/docs/hosting.md)); a server with these modules also serves the launcher and the mGBA fork.

- **Downloads:** the [nightly](https://github.com/RollinJay/IkemenGo-Nakama/releases/tag/nightly) pre-release, rebuilt at 8 PM Pacific time on each night after new commits to `main`.
- **Details:** [nakama/README.md](nakama/README.md) describes the online features, the server modules and their settings, and the menu items; [nakama/lobby-screenpack.md](nakama/lobby-screenpack.md) describes the lobby screens and how a screenpack styles them.
- **License:** unchanged, MIT (see [License](#license)).

## Features
Ikemen GO aims for backwards-compatibility on par with M.U.G.E.N version 1.1 Beta, while simultaneously expanding on its features in a variety of ways.

This does not mean bug-for-bug emulation. Behavior may intentionally differ when matching M.U.G.E.N would mean preserving bugs, quirks, or unnecessarily limiting the engine.

Refer to [our wiki](https://github.com/ikemen-engine/Ikemen-GO/wiki) to see a comprehensive list of new features that have been added in Ikemen GO.

## Installing
Ready-to-use builds are available in the [releases section](https://github.com/ikemen-engine/Ikemen-GO/releases). Stable releases use tags such as `v1.0.0`, while release candidates use tags such as `v1.0.0-rc.1` and are marked as pre-releases. [Nightly builds](https://github.com/ikemen-engine/Ikemen-GO/releases/tag/nightly) are updated after each commit to `develop` and may be less stable.

This fork's own builds are on its [releases page](https://github.com/RollinJay/IkemenGo-Nakama/releases): the [nightly](https://github.com/RollinJay/IkemenGo-Nakama/releases/tag/nightly) pre-release, rebuilt at 8 PM Pacific time on each night after new commits to `main`, for Windows, Linux, macOS and Android. The links above lead to upstream's builds, which do not have the fork's online play.

### System requirements
| Platform | Minimum |
|---|---|
| Windows | Windows 10 (64-bit) |
| macOS | macOS 13 Ventura (Apple Silicon) |
| Linux | x86-64 with glibc 2.35+, e.g. Ubuntu 22.04, Debian 12, Fedora 36 |
| Android | Android 13 (API 33, arm64) |
| iOS / iPadOS | iOS 17 (arm64 device; no simulator) |

A GPU supporting OpenGL 3.3, OpenGL ES 3.2 or Vulkan is required.

> Windows 7/8 and 32-bit Windows are no longer supported; use an older release if
> you need them. Intel macOS builds are not currently published.

## Running
Download the ZIP archive that matches your operating system and extract its contents to your preferred location.

On Windows, double-click `Ikemen_GO.exe`.
On macOS or Linux, double-click `Ikemen_GO.command`.
On Android, install `ikemen-go.apk` from the Android archive.
On iOS / iPadOS, sideload `Ikemen_GO-<version>-ios.ipa` with [AltStore](https://altstore.io/) / [SideStore](https://sidestore.io/) (for updates, add the `altstore-source.json` link from the same release as a source) or [Sideloadly](https://sideloadly.io/), which sign it with your Apple ID. Free Apple IDs require refreshing the app every 7 days. Jailbroken and [TrollStore](https://github.com/opa334/TrollStore) devices can install it directly.

In this fork, the Android app asks for the game's folder on its first start, and:
- **Glyphs:** the on-screen buttons show the screenpack's glyphs. Each shows the glyph of the attack it plays through the player's controller mapping, by default the screenpack's `^LK` on A and `^LP` on X. A screenpack can change this in `[Touch Controls]` (see `src/resources/defaultMotif.ini`).
- **Layouts:** in the classic and grid layouts the attack buttons stand in columns: the lights (LP over LK), the mediums, the heavies, then W over D next to the heavies, with Start and Menu at the bottom middle (or Start in a hidden button's place when the screenpack's `[Touch Controls] start.slot` puts it there). A column moves over only when both its buttons are hidden. Besides those, the buttons can be laid out as four arcade panels (slagcoin.com's Japanese 8-button layouts: Straight, Vewlix, Arch and Staggered), the d-pad where the stick is, scaled to the screen. The screenpack chooses one (`[Touch Controls] layout`, with `panel.top` / `panel.bottom` saying which button goes where), and players can choose another in Options > Input Settings > On-screen Controls > On-screen Layout.
- **Analog sticks:** hidden by default. Options > Input Settings > On-screen Controls > On-screen Sticks (config.ini's `[Input] TouchSticks`) shows them in the classic and grid layouts; they never show on an arcade panel.
- **Moving the buttons:** Options > Input Settings > On-screen Controls > Edit On-screen Buttons, or Edit layout under the settings button, lets players drag each button and the d-pad, resize them and fade them. Each layout keeps its own changes on the device.
- **Hiding:** the buttons hide while a controller is connected, which then plays as their player. The small settings button at the top left chooses Automatic, Always show or Always hide.
- **Keyboard:** it opens with a text box, and the game shrinks to the part of the screen above it, so that the box stays in sight. After Back has closed it, the keyboard button at the top opens it again, and so does a controller button that confirms in the game's menus (the title menu's `menu.done.key`). One that goes back there (`menu.cancel.key`) cancels the text box.
- **TV remote:** it never plays as a controller. As in other Android apps, its arrows move a highlight between the buttons on the screen, and OK presses the highlighted one for as long as it's held. While a text box's keyboard is closed, the highlight goes to the keyboard button.
- **Back:** works as Escape.

The iOS app has the same on-screen buttons: glyphs, layouts, moving the buttons (Edit layout is under its settings button too), hiding and the keyboard. It has no TV remote or Back handling.

## Developing
These instructions are for those interested in developing the Ikemen GO engine itself. Instructions for creating custom stages, fonts, characters and other resources can be found in the community forum.

### Building
For setup and platform-specific steps, see [BUILDING.md](./BUILDING.md).
It covers Windows, Linux, macOS, Android, and iOS.

### Debugging
In order to run the compiled Ikemen GO executable, you will need to download the [engine dependencies](https://github.com/ikemen-engine/Ikemen-GO-Screenpack) and unpack them into the Ikemen-GO source directory. After that, you can use [Goland](https://www.jetbrains.com/go/) or [Visual Studio Code](https://code.visualstudio.com/) to debug.

### Starting in a menu
`-menu <path>` starts the game in a place of its menus, with the full screenpack, music, mods and online features, which makes testing quicker. It skips the logo and intro storyboards and the title screen (attract mode's too), then selects each item of the path in turn, as if the player had moved the cursor to it and confirmed it. After that the game is the player's, and backing out works as usual.

The path is the menu items' names, one per menu level, separated by dots: the names in the screenpack's `menu.itemname` keys in `[Title Info]`, and in `[Option Info]` after `options`. A name that is not in a menu but in one of its submenus (only one) stands for the path to it, so `-menu training` works whether the screenpack puts training in the main menu or in a submenu, and `-menu menuvideo` opens the options' video settings. After `netplaysettings`, the path goes on with the `[Option Info]` `menunetplay` items. A wrong name prints the paths of that menu's items and leaves the player in it. In the options menu, a setting that the path confirms changes as a press of confirm would change it. The path ends at an item that starts a netplay or replay session (host, join, online match, lobbies, replays), as both sides of those menus must make the same selections, and at the RANKINGS screen. Host and the online matches skip their match settings screen and use its last choices (kept in `save/lobby.json`).

```
./Ikemen_GO -menu training
./Ikemen_GO -menu menuversus.versus
./Ikemen_GO -menu menunetwork.onlinelobby
./Ikemen_GO -menu menunetwork.onlinematch -nakama-config host-profile.json
./Ikemen_GO -menu options.menuvideo
./Ikemen_GO -menu netplaysettings   # the netplay settings, where the network submenu has them
./Ikemen_GO -menu nonsense      # prints the main menu's item names
```

Android and iOS have no command line, so this is for the desktop builds.

### Simulating bad connections
The game has a network simulator built in, in the spirit of [Clumsy](https://jagt.github.io/clumsy/) or Linux's netem, for testing netplay, rollback and watching on a bad connection. It needs no administrator rights and works the same on Windows, Linux, macOS and Android. It is off unless one of these gives it a profile (the first one set wins):

- the `-netsim "<profile>"` command-line option,
- the `IKEMEN_NETSIM` environment variable,
- `NetSim` in the `[Debug]` section of `save/config.ini`.

The log shows the profile at start (`netsim: ON ...`, one line per shaped path and direction, and the seed), and every 30 seconds what each path did (packets, losses, duplicates, retransmissions).

A profile is a list of `key=value` items. Every value is **one way**, applied to each direction, so `lat=40` adds 80 ms to the round trip.

| Key | Meaning |
| --- | --- |
| `lat=<ms>` | Fixed latency (`80`, `80ms` or `0.08s`). |
| `jitter=<ms>` | Each packet's delay is `lat` ± up to this. On UDP packets then overtake each other, unless `reorder=0`. |
| `reorder=0` | Jitter keeps the packets in order. |
| `loss=<%>` | Random loss. |
| `burst=<n>` | Losses come in bursts of about `n` packets (Gilbert-Elliott), with the same average `loss`. |
| `dup=<%>` | Packets delivered twice. |
| `bw=<rate>` | Bandwidth cap: kbit/s (`256`, `256k`), Mbit/s (`2m`) or bytes (`32kB`). |
| `queue=<ms>` | How long a UDP packet may wait for the bandwidth cap before it is dropped (500 ms by default). |
| `outage=<ms>/<ms>` | Periodic outages: everything is dropped for the first duration, at the end of every period of the second. `outage=500/10000` is half a second without anything every 10 seconds. |
| `seed=<n>` | Repeats a run's random choices exactly (the log gives the seed of each run). |
| `off` | Clears what came before it, for the paths and directions of its section. |

A preset stands for a list of keys and starts from nothing: like `off`, it first clears what came before it for its section, so `bad;udp:transatlantic` gives UDP the transatlantic profile alone. Keys after a preset change it. The presets: `lan`, `wifi`, `4g` (`lte`), `3g`, `transatlantic`, `transpacific`, `congested`, `bad` (70 ms ± 40, 5% loss in bursts, 1% duplicates, a 300 ms outage every 15 s) and `outage`. `src/netsim.go` lists their values.

Sections separated by `;` apply to one kind of traffic and/or one direction. Where they set the same key, the more specific section wins, whatever their order: all paths, then a direction (`in:`), then a path (`udp:`), then a path and direction (`udp.in:`), so `udp:lat=50;lat=10` still gives UDP 50 ms. Within a section, later items win.

- `udp:` every UDP datagram between the players: the P2P handshake and its paths (direct, IPv6, the server's UDP relay), and what the P2P connection carries (GGPO, the netplay stream, pings), as well as legacy `-ip` rollback's GGPO socket.
- `ws:` the Nakama websocket: matchmaking, lobbies, chat, signals, the websocket relay and the watch stream the server relays.
- `watch:` the watch stream only, on a watch link's own P2P connection or on the websocket. Each direction a `watch:` (or `watch.in:` / `watch.out:`) section names takes the watch profile, built from the sections for all paths and the watch ones (not from `udp:` or `ws:`); a direction none names keeps the profile of what carries it. `watch:off` leaves the watch stream unshaped while everything else is impaired (`bad;watch:off`). On the websocket the watch messages stay in its one ordered stream: their profile sets their delay, but they never overtake the messages sent before them, nor are overtaken by later ones.
- `tcp:` legacy `-ip` netplay's TCP session.
- `in:` / `out:` (or `down:` / `up:`) what this game receives / sends; combined as `udp.out:`, `ws.in:` and so on.

UDP traffic gets datagram behaviour. The websocket and TCP are streams, as the real ones are: nothing is lost, duplicated or reordered there; a loss costs a retransmission delay (at least 200 ms) that holds back everything after it, and an outage stalls the stream until it ends. Closing a shaped socket first waits (at most 2 seconds) until what was sent on it is delivered, as a real network still delivers what it took: the goodbyes a P2P session sends as it ends, the last websocket messages, the last TCP writes. Not simulated: Nakama's HTTP calls (sign-in, RPCs), STUN, the UDP relay's join and keepalive messages, and websocket ping/pong frames.

Examples:

```sh
# A bad Wi-Fi link for everything
./Ikemen_GO -netsim wifi
# 80 ms ± 20 each way, 2% loss, 0.5% duplicates, 256 kbit/s, a 0.5 s outage every 10 s
./Ikemen_GO -netsim "lat=80,jitter=20,loss=2,dup=0.5,bw=256k,outage=500/10000"
# Only the player link is bad; the server is fine
./Ikemen_GO -netsim "udp:4g,loss=3"
# Watch smoothness: the watch stream jitters a lot, nothing else is touched
./Ikemen_GO -netsim "watch:lat=100,jitter=80"
# A slow uplink, losses only on the way in, repeatable
IKEMEN_NETSIM="out:bw=128k;udp.in:loss=5,burst=3;seed=42" ./Ikemen_GO
```

Only one of the two games needs a profile: with `lat=40` on one side, the round trip between them grows by 80 ms. To test watching, give the profile to the watcher's game (`in:`) or to the publishing player's (`out:`).

## Troubleshooting
If you run into any issues with Ikemen Go, you can report it on our [issue tracker](https://github.com/ikemen-engine/Ikemen-GO/issues). It is recommend to read [this page](https://github.com/ikemen-engine/Ikemen-GO/blob/develop/CONTRIBUTING.md) before submitting a bug report.

## References
- [The original reposity of Ikemen GO.](https://osdn.net/users/supersuehiro/pf/ikemen_go/) This project was forked from this repository due to its original author seemingly abandoning the project.

- [The default motif bundled with the engine.](https://github.com/ikemen-engine/Ikemen-GO-Screenpack) Note that this motif is licensed under CC-BY 3 rather than Ikemen GO's source, which is MIT.

## Name
"Ikemen" is an acronym of:

**い**つまでも **完**成しない **永**遠に **未**完成 **エン**ジン  
**I**tsu made mo **K**ansei shinai **E**ien ni **M**ikansei **EN**gine

## License
Ikemen GO engine is under the MIT License.
Bundled screenpack assets are under Creative Commons licenses.
See [LICENCE.txt](LICENCE.txt) for more details.
This program dynamically links FFmpeg (LGPL v2.1); the iOS build links it statically, and the full source of the engine and the iOS app is public so it can be relinked.

The exact corresponding source for the FFmpeg build is provided on the [release page](https://github.com/ikemen-engine/Ikemen-GO/releases/latest) as `src_ffmpeg.tar.gz`. You may rebuild this application against a modified FFmpeg.
