# IKEMEN GO Nakama Matchmaking Layer

This integration adds an engine-side Nakama client, Lua bindings, ranked/unranked matchmaking, authoritative 8-player lobbies with screenpack-configurable lobby screens, online names chosen in the game and shown on the fight screen, chat access, Elo ratings changed once per ranked set when both players' claims of its winner agree (with both players' replays of the set kept on the server for its moderators) and shown as levels that each server sets, with a leaderboard per game, NAT-discovery/hole-punching primitives, rollback-resolved replay streaming, which lets lobby members watch the match being played, and match replays, which save online matches (and, optionally, local ones) with their description and the players' accounts.

## Runtime model

Nakama is the control plane. IKEMEN GGPO remains the gameplay simulation and rollback system.

```text
Nakama
  ├─ authentication and online names
  ├─ ranked / unranked matchmaking
  ├─ Elo storage, ranked sets and their replays (for moderators)
  ├─ levels, leaderboards and ranked notifications
  ├─ authoritative lobbies (up to 8 players)
  ├─ lobby discovery and room IDs
  ├─ chat
  ├─ P2P signaling / delayed replay distribution
  └─ the relay of a P2P session that finds no UDP path

IKEMEN / GGPO
  ├─ deterministic simulation
  ├─ rollback
  ├─ gameplay UDP transport
  └─ replay input recording
```

Nakama passes connection details, and carries the fight itself only when no UDP path works (see [The connection ladder](#the-connection-ladder)). Both players' clients exchange UDP candidates through the Nakama match, punch a path through their NATs, and then keep that one UDP socket for the whole online session (see [Online sessions](#online-sessions)). IKEMEN's netplay session (config sync, seed, menu lockstep, loading rendezvous) runs over it as a reliable KCP stream, and each rollback match gets its own GGPO channel on the same socket. When a Nakama P2P connection is ready, it replaces the TCP connection and the TCP-negotiated rollback UDP port.

The pinned `github.com/ikemen-engine/ggpo` dependency is bundled under `third_party/ggpo` with the small `transport.NewUdpFromPacketConn(messageHandler, net.PacketConn)` constructor required by the Nakama transport handoff. The reproducible patch is retained under `patches/ggpo-nakama-transport.md`.

## Replay streaming

A rollback match played inside a Nakama match (a lobby, or the coordination match of a matchmaker pairing) is published as a replay stream: both players' inputs, taken from the rollback session once they can no longer change, sent through the Nakama match. A client with the same game content replays the match from those inputs; no video and no game state is sent. The lobby screens use this to let members watch the match being played (see [Watching a lobby match](#watching-a-lobby-match)).

The netplay session's host publishes the stream: in a lobby, the pairing's player 1; after matchmaking, the first player of the matchmaker's result. Publishing is on by default; `nakama.setReplayPublish` turns it off, or changes the delay and the match description, for the matches that follow (see [Lua API](#lua-api)). A ranked session is the exception: both players publish their stream, whatever `nakama.setReplayPublish` said, with a delay of 2 seconds (enough to wait out rollbacks), and the server keeps both streams for its moderators instead of relaying them (see [Ranked sets](#ranked-sets)). Their header and end carry more than other streams' do (see the table below), so that the server can make match replay files of them.

Only frames older than the broadcast delay are sent. The delay is `Netplay.Rollback.ReplayBroadcastDelay` (10 seconds by default) or the delay given to `nakama.setReplayPublish`:

```text
60 frames/second × 10 seconds = 600 frames
```

A Turns match is played as one rollback session per character change, and each session publishes a stream of its own. The streams of one match share the match description and are numbered by their segment: 0 for the stream that starts in the match's first round, then 1, 2 and so on.

A stream consists of four kinds of message:

| Message | Content |
|---|---|
| Header | A stream ID; the delay; IKEMEN's sync settings and content fingerprint (the host's settings that the netplay session applied to both players); the random seed and the frame counters at the start of the match; the stage (its definition file, after a random choice is resolved); the rules the match started with (round time, ticks per timer count, rounds each side needs to win, draws allowed); the match context (match number, home side, each side's consecutive wins and score before the match, and the rounds counted so far in a run whose rounds carry over); the game parameters (whether life, rounds and music carry over from the previous match, the Turns member each side starts with, whether characters' dialogues play); the input slot each player reads and each player's AI level; the publisher's match description; the segment number; the version of the game that published it; and, in a ranked session, each player's state at the start (as in a match replay file). |
| Chunk | 30 frames of input in IKEMEN's replay input representation: 8 controller slots × 8 bytes per controller per frame. A chunk is sent once all of its frames are older than the delay, so a stream sends two chunks per second; the last chunk of a stream can be shorter. |
| End | The last frame of the stream; in a ranked session, also the files the match depends on, with the start of their SHA-256, as a match replay file lists them. |
| Reset | The stream is withdrawn, with a reason. |

A rollback that reaches an already-published frame withdraws the stream with a reset message instead of allowing a speculative frame to remain visible to spectators.

Each client keeps the 16 most recent streams it received, one `NakamaReplayBuffer` per stream ID. A buffer stores its stream's frames in order, accepts chunks that arrive out of order or twice, and ignores data of other streams. `nakama.startSpectatorReplay()` plays a received match as a replay (a live replay):

- It starts from segment 0 of the match that the latest stream belongs to, and continues with the next segment each time a Turns match changes characters.
- It starts once 60 frames are buffered (or the stream's delay, when that is shorter), or once the stream has ended.
- It refuses to start when this game's content fingerprint differs from the one in the header (see [Game compatibility](#game-compatibility)).
- The header's rules (round time, ticks per timer count, rounds to win, draws), match context and game parameters replace the ones the spectator's screens set up, so the spectator's fight ends when the players' did, and each player reads the input slot it read in the players' games.
- Frames that have not arrived are waited for, up to 20 seconds plus the stream's delay, with the window kept responsive; a stream that is withdrawn, or stalls for longer, ends the replay.
- The Pause key pauses a live replay without losing its place.
- A spectator more than 240 frames (4 seconds) behind the newest frame received plays at 4× speed until 90 frames are left, so that a spectator who starts late finishes close to the players. The end of a stream sends its last seconds at once; those count as not yet received, so the end of a match plays at normal speed.

## Match replays

A match replay is a file that holds one match: a description of the fight, the files its simulation depends on, and its inputs. WATCH MODE > REPLAY plays it by loading the fight it describes, as a lobby spectator loads a watched match (see [Watching a lobby match](#watching-a-lobby-match)), instead of replaying the menus that led to the fight. A roster or screenpack changed since the recording therefore does not change the characters or the stage that load.

### Which matches are saved

The game saves match replays to `save/replays`:

- **Online matches**, with rollback netcode: every match of a netplay session, versus or co-op (two players on side 1 against the CPU). Both players' games save it; lobby matches, matchmade matches and direct Host/Join matches are saved alike. Online play through Nakama always uses rollback netcode (see [Netcode](#netcode)); Host/Join matches use it when the Netcode option is Rollback.
- **Local versus matches**, when the Local Versus Replays option is on (`Config.LocalVersusReplays`, Options > Engine Settings; off by default): matches with players on both sides, in VS Mode, Team Versus, Versus Co-op, and a challenger's match in arcade (the modes in `replay.versusModes`).
- **Matches against the CPU**, only in the game modes a game lists in `replay.recordModes` (none by default), for example the modes of its score or challenge leaderboards. Training is never saved: its settings change the match outside its inputs.

Each file is named after the match's date and its two sides: the players' online names and tags for players who played online, otherwise the name of the side's first character. For example `2026-09-29_17h25m03s KAI (7841) vs ElPeleador (6321).replay`, `2026-09-30_00h11m50s KAI (7841) & ElPeleador (6321) vs Kung Fu Man.replay` for a co-op match, and `2026-09-30_00h48m50s Kyo vs Iori.replay` for a local match.

A game whose leaderboards want a replay with each score can send the file of the match that set it: `replayLastMatchFile()` returns the last file saved. The server does not check replays: it keeps the replays of ranked sets for its moderators to watch (see [Ranked sets](#ranked-sets) and [Current implementation boundary](#current-implementation-boundary)).

### What a file holds

| Part | Content |
|---|---|
| Match | The engine version and the date. The files the match's simulation depends on, with the start of their SHA-256: each character's definition, command, state and animation files, the stage's definition, the fight screen definition and the common files. The match description the scripts give (`external/script/replay.lua`): the kind of match (`lobby`, `match`, `netplay` or `local`), whether it was ranked, the game mode, the rounds and round time, which select.def character parameters were in use, the team modes, each side's characters in fight order (roster position, select.def entry, definition file, name and palette), whether it was a co-op match, the lobby (name, room ID, pairing) and, for an online match, the players (user ID, username, online name and tag, and their side; in a co-op match, member 1 or 2 of side 1) and whether the fight screen showed their names. |
| Session | One per stretch of rounds played without a character change: a Turns match has one per character change. The replay stream's header (see [Replay streaming](#replay-streaming)): IKEMEN's sync settings and content fingerprint, the random seed, the frame counters, the stage, the rules, the match context, the game parameters, the input slot each player read and each player's AI level, and whether the match was played offline (which the IsHost trigger reads: a local match has no host). For each player, its state when the session started: life, power, guard and dizzy points, red life, the character's variables and maps, and whether the CPU controls it. |
| Frames | The session's inputs, in the replay stream's chunk format, up to 600 frames per record. |
| End | The session's last frame. |

An arcade or survival run carries state from match to match: the score, the match number, consecutive wins, life in survival, and characters kept from the previous match with their variables. Each file records the state its match started with, so the replay of a run's third match plays by itself.

The file is gzip-compressed JSON lines, one gzip member per session, so that a file cut short (the game stopped while saving) keeps its complete sessions. The two players' files of an online match hold the same inputs, except the last few frames, which can differ: each game stops saving at its own last frame, which can include inputs it had predicted but not yet received from the other player when the match ended.

A server's replay of a ranked set (see [Watching a ranked set's replay](#watching-a-ranked-sets-replay)) has the same records, written as plain JSON lines without gzip, and holds every match of the set: each match record is followed by that match's sessions. The game reads both forms, and plays the matches of such a file one after another.

### Recording a local match

A local match is recorded so that its replay reads exactly what the match read:

- A recorded match runs at 60 frames per second, as online matches and their replays do; the Framerate setting does not apply to it.
- The controllers are read once per frame, when the match first reads one, and everything that reads a controller in that frame gets that reading, as in an online match. Button assist therefore applies per controller: characters sharing a controller (a Tag team) see the same assisted input.
- Pausing the match, with the pause menu, the Pause key or a frame step (Scroll Lock), is not part of the replay, at any game speed. A paused recorded match stands still: its clock holds, and it does not move on to the next round. The Lua code the game runs every frame (`Common.Lua`, which mods such as the rematch prompt hook into) waits while it is paused. When it resumes, the random numbers and the menus' reading of the controllers are as they were when it paused, so a button still held when it resumes counts as a new press. A frame step runs the match for one frame at the game's speed, which is more than one tick when the game runs faster than normal. A replay pauses and steps the same way.
- A speed set with the debug speed keys is reset to normal when a recorded match starts.

A change made to a match from outside it cannot be replayed, so recording stops at anything that can make one: any debug key or debug console command, loading a saved state, resetting the round or restarting the match from a menu, and changing the game speed, the input slots or a sync setting (for example from the pause menu's options). A character can make such a change too: resetting the round or restarting the match (the MatchRestart state controller, which does nothing during a replay), or loading a state saved with the F10 key rather than by a character. So can a script that pauses the match itself to wait for its players' answer (a mod's prompt), since a replay does not have the answer. The frames before the change are saved, the rest of the fight is not recorded, and the log names the reason.

The screens after a match (victory, results, continue) are not replayed. Lua code a fight is launched with (`launchFight`'s `lua` parameter) is not saved, since a replay file can come from anyone; a replay of such a fight runs without it. A game whose rollback sync test is on (`Netplay.Rollback.DesyncTestFrames` above 0) runs offline matches in the rollback loop and does not record them.

### Playing a match replay

- Each character is found by its select.def entry, or else by its definition file, which is added for the fight. A character or stage this game does not have stops the replay with a message.
- Files the match depends on that differ from the recording, and a different engine version, are listed first; the player chooses to play anyway (the replay may then play differently) or to go back.
- The recording's sync settings apply while it plays, as for a spectator, except the common files and code (see [Game compatibility](#game-compatibility)), which stay this game's. A replay whose strict settings, or common files and code, differ from this game's does not play.
- The rules recorded with each session (round time, ticks per timer count, rounds to win, draws), its match context and its game parameters replace the ones the screens set up. select.def character parameters, command-line flags or lobby settings that differ where the replay plays do not change them.
- Each player reads the input slot it read in the match: a ranked set's match played after the players switched sides replays each player's inputs on the side they played. The CPU's players get the AI levels they had, and every player starts each session with the state it had.
- The players' online names show on the fight screen when they did in the match (an online versus match).
- Holding a button plays at 4× speed. The Pause key pauses a replay without losing its place, and Scroll Lock then steps it one frame at a time. Esc leaves the replay; the players' own menu button, pressed in the match to pause it, does not.
- The victory and results screens are skipped.
- A file that holds several matches (a server's replay of a ranked set) plays them in order, until a match cannot play or the player leaves one with Esc. A match whose inputs stop before its end (a file cut short, or a Turns match whose next session is missing) counts as one that cannot play: the replay stops there and says why.

`Ikemen_GO -replay <file>` plays a match replay without the menus and quits: with exit status 0 when every match of the file played to its end, 1 otherwise (a match that could not play or stopped early, or one left with Esc). It writes its messages to the log instead of the screen, and plays content that differs from the recording without asking. `-replay-stats <file>`, given with it, writes the statistics of each match played (as `getGameStatsJson` returns them: the winning side, counted from 0, each round's winner and each character's life at its end) to that file as a JSON list.

A replay records the players' user IDs. Names and tags are kept as they were at the time, for display: results, ranked sets, lobby records and replays all tell players apart by their user IDs, so two players who share a name and a tag stay distinct.

### Session replays

The game also records the replay of a whole netplay session, from its first menu, as it did before match replays; delay-based netplay (Host Game / Join Game with the Netcode option on Delay-based) saves only that. When the session ends (`replayStop`), the file is removed if each of the session's matches has a match replay. A match has none when the scripts did not describe it (`replaySetMatchInfo`) or its file could not be written. A quick match from the command line (`-nakama-match`) is described when each side has one player, with no AI, input remapping or life and power flags; otherwise it is kept in the session replay only. Its players' names are filled in when the match is saved, since the server's answer can arrive after the fight began. The replay menu plays a session replay by replaying the netplay session from its first menu. What came from the server is not in it: the online rematch choices and the ranked set (see [Online rematch coordination](#online-rematch-coordination)). A match that a choice ended plays on to its own end, and the screen after a ranked set does not show; the replay picks up again at the next match.

A replay file can come from anyone, so playing one reads only files inside the game's folder and runs only this game's code: a character or stage is a definition file with a relative path, the files compared are regular files of at most 64 MB, and the common files and code are this game's. A file holds at most 64 sessions and three hours of frames; a longer online match is kept only in the session replay, and a longer local match is saved up to that length.

### Match replay Lua API

```lua
-- Saves each described rollback match of the netplay session that follows
-- to dir, one file per match; without dir, stops (replayStop also stops).
-- Raises an error when dir cannot be created. A session replay started with
-- replayRecord after this call is removed as saving stops, unless one of
-- the session's matches has no match replay.
replaySaveMatches("save/replays")
-- The next online match's description, saved as JSON. The scripts call it
-- just before each netplay fight (hook "start.f_game"); nil: the next match
-- is not saved as a match replay.
replaySetMatchInfo({kind = "lobby", selection = ..., players = ...})
-- Saves the next offline fight (every round and Turns character of the
-- game() that follows) to dir, described by info. Raises an error during an
-- online session or a replay, without a description, or when dir cannot be
-- created.
replayRecordLocal("save/replays", {kind = "local", selection = ...})
-- The file of the last match replay saved, online or local ("" for none).
local path = replayLastMatchFile()
-- nil for a replay of a whole session. Otherwise, for match n of the file
-- (default 1; a server's replay of a ranked set holds several), info (the
-- description), engine, this_engine, same_engine, date, sessions, frames,
-- stage, ai_levels (by player number), turns_offset (by side: how many
-- Turns members the fight skipped), match (n), matches (how many the file
-- holds) and content_listed (false when the file does not list the files
-- the match depends on: a server's replay of a match whose end did not
-- arrive); or nil and an error for a file that cannot be read.
local rp, err = replayMatchInfo(path, n)
-- The files match n depends on that differ in this game, given this
-- game's definition files of its characters and stage: a list of
-- {label, file, status}, status changed, missing or added (empty when the
-- file does not list them). Raises an error for a file that cannot be read.
local diffs = replayMatchContent(path, {p1 = {def1}, p2 = {def2}}, stageDef, n)
-- Starts playing match n (default 1); the scripts then load the fight it
-- describes (launchFight).
replayMatchPlay(path, n)
-- The user IDs set with the fight screen's names for the players now on
-- sides 1 and 2 ("" for none).
local u1, u2 = nakama.matchUsers()

-- external/script/replay.lua: the modes whose matches against the CPU are
-- saved (none by default), and the local versus modes saved when
-- Config.LocalVersusReplays is on.
replay.recordModes.arcade = true
replay.versusModes = {versus = true, versuscoop = true, challenger = true}
```

The messages about a replay that cannot play or differs from this game are `[Warning Info]` texts: `text.replayfailed.text`, `text.replaychars.text`, `text.replaystage.text`, `text.replaycontent.text`, `text.replayengine.text`, `text.replayunlisted.text`, `text.replaystopped.text` and the words they list (`text.replaystagefile.text`, `text.replayfightfile.text`, `text.replaychanged.text`, `text.replaymissing.text`, `text.replayadded.text`, `text.replaymore.text`).

## Lua API

The global `nakama` table exposes:

```lua
nakama.connect({
    host = "127.0.0.1",
    port = 7350,
    server_key = "defaultkey",
    ssl = false,
    game = "my_game",
    build = "1.0.0",
    region = "us-west"
})

-- One handler per event; a named handler is kept beside it and beside
-- other names: nakama.on(event, fn, name), removed with nakama.on(event, nil, name).
nakama.on("connected", function(event, data) end)
nakama.on("matchmaker_matched", function(event, data) end)
nakama.on("match_joined", function(event, data) end)
nakama.on("chat_message", function(event, data) end)
nakama.on("replay_chunk", function(event, data) end)
nakama.on("p2p_connected", function(event, data) end)
-- A notification from the server: data.payload has id, subject, code,
-- content (decoded: a table, or the text when it is not JSON), sender_id,
-- create_time and persistent. The ranked ones are described under Levels.
nakama.on("notification", function(event, data) end)

nakama.matchmake("ranked", 1000, 100)
nakama.matchmake("unranked")
-- A quick match with the player's rules (each optional; a rule left out is
-- Any): see Quick match rules. Ranked searches ignore them.
nakama.matchmake("unranked", {rules = {rounds = 2, time = -1, auto_guard = false}})
-- A ranked search's matching scope, 'near' or 'open': see Ranked matching
-- scope. (The positional form above sends none: the server then uses its
-- elo_range, 100, as for an older game.)
nakama.matchmake("ranked", {matching = "open"})
-- Where the search looks first, either mode: 'priority' (the default: the
-- player's region, then nearby regions, then worldwide) or 'open'
-- (worldwide from the start): see Region priority.
nakama.matchmake("unranked", {region_search = "open"})
-- nakama.status().match_rules: once a quick match is paired, the rules the
-- session plays by, from both players' tickets (an empty table: the host's
-- own options). nil for a ranked session and a lobby pairing.

-- Lobbies: the settings, state, events and commands are described under Lobbies.
nakama.createLobby({
    settings = {
        name = "Friday Night Fights",
        format = "winner_stays_on",
        max_games = 3,
        rounds = 3
    }
})
nakama.listLobbies()
nakama.findLobby("K7M2QX")
nakama.joinMatch(lobby_id, nil, {code = "K7M2QX"})

-- Tournament RPCs (ikemen_tournament_* only, lowercase letters, digits and
-- underscores; see Tournaments). payload is a table (lists stay lists, {} is
-- the empty object); tag comes back with the answer. Returns true when sent,
-- or false and why not (another id, or not connected). The answer arrives
-- as an "rpc" event: data.payload = {id, tag, code (the server's error code,
-- 0 on success), answer (the decoded answer, on success)}, data.error on a
-- failure.
nakama.rpc("ikemen_tournament_floor", {id = tournament_id, as = "board"}, "board:1")
nakama.on("rpc", function(event, data) end, "mymod")
-- The device's time zone offset in seconds at a Unix time (now when left
-- out): time.Local's, or, where time.Local is UTC while the device names
-- another zone (Android), that zone's; 0 when neither gives one. It needs
-- no connection. The tournament screens show the server's start times in
-- the player's zone with os.date("!*t", epoch + nakama.localOffset(epoch)).
local offset = nakama.localOffset(starts_at)

-- Nakama chat channels. Lobby rooms have their own chat (see Lobbies).
nakama.joinChat(room_name)
nakama.sendChat(channel_id, "hello")

-- Ranked sets (see Ranked sets). The engine keeps the set's state; the
-- scripts record each match's winner and claim a decided set's winner with
-- the server, once per set: submitRankedSet() returns true and the set's ID
-- when it sends the claim (false when the set is not decided, was claimed
-- already, or the game is not signed in). The engine sends the claim again
-- until the server's answer is final (see Claims sent again). Each answer
-- arrives as "ranked_result": data.payload has set_id, status, final (no
-- more sends), sends (how many so far) and the server's answer (with
-- result, see Claims and ratings); status is settled, disputed, void,
-- refused (the server refused the claim: data.error says why), open (the
-- other player's claim has not come), error (no answer: data.error) or
-- expired (a day old, no longer sent). A set that takes no more claims
-- refuses one that did not count with its status (settled, disputed or
-- void, with data.error and without the server's answer). The first version's call,
-- submitResult, is accepted for recorded ranked sets only, and answers
-- with "result".
-- rankedSet(): active, best_of, matches, p1_wins, p2_wins, p1_id, p2_id
-- (the set's players in the matchmaker's order), p1_side, p2_side, winner
-- (1 or 2, 0 until the set is decided), set (its number in the session)
-- and match_id (the ranked session's match id), switch_sides,
-- winner_keeps_selection, server_rules (true when the set is played by the
-- server's match rules) and rules ({rounds, time, life, ...}: those the
-- server sets), among others.
local rs = nakama.rankedSet()
nakama.rankedSetRecordMatch(winner_side)   -- true when the match decides the set
local sent, set_id = nakama.submitRankedSet()
-- The claims that wait for a final answer: set_id, match_id, set, created
-- (Unix time), sends and next (seconds until the next send).
local waiting = nakama.rankedClaims()
-- Reads the claims an earlier run left in save/ranked_pending.json (the
-- first time) and sends every claim now; online.lua calls it at the start.
nakama.resumeRankedClaims()
nakama.submitResult(match_id, opponent_user_id, "my_game", 1, replay_hash)

-- Tournament sets (see Tournaments (phase 3): online sets). beginSet
-- begins a tournament set in the ranked set: a and b in the server's
-- order, host the player on side 1 ("a" by default). Call it after
-- joinMatch(session) and before the P2P session opens; it needs the
-- signed-in account to be a or b. The set is counted, sides are switched
-- and the winner keeps their pick as in a ranked set, and the guest checks
-- that the host plays by rules (the call's frozen rules). Returns true, or
-- false and why. local = true is a set on a setup: no session, no claim
-- (the side rules only). rankedSet() then also has kind ("tournament"),
-- tournament ({id, set, gen}) and local.
nakama.beginSet({kind = "tournament", id = tournament_id, set = "W1-1", gen = 3,
    players = {a_user_id, b_user_id}, host = "a", best_of = 3,
    switch_sides = false, winner_keeps = false, rules = {rounds = 2}})
-- For a tournament set, submitRankedSet() claims with the tournament
-- (ikemen_tournament_claim {id, set, gen, winner, scores}), test AI or
-- not, never as a ranked set, and returns true and "t:<id>:<set>:<gen>";
-- a local set is never claimed. Claims wait in save/tournament_claims.json
-- and are sent again as ranked claims are, until the answer is final. Each
-- answer arrives as "tournament_result": data.payload has set_id, id, set,
-- gen, status, final, sends and the server's answer; status is recorded,
-- disputed, superseded (final), waiting (sent again), refused, error or
-- expired.
nakama.on("tournament_result", function(event, data) end, "mymod")
-- The tournament claims that wait for a final answer: set_id, id, set,
-- gen, created, sends and next.
local waiting_sets = nakama.tournamentClaims()
-- Reads the claims an earlier run left in save/tournament_claims.json
-- (the first time) and sends every claim now; online.lua calls it next to
-- resumeRankedClaims.
nakama.resumeTournamentClaims()

-- The ready bit of a netplay session's menus (see The screen after a
-- ranked set). setReady raises or lowers this game's bit in the frames it
-- sends from now on (synchronize() lowers it); ready() is whether both
-- games' bits are up in the frame the menus run on now (ready(1) or
-- ready(2): the inputs read as player 1's or 2's), in a session or the
-- replay of one; sessionFrame() returns the session's frame number (-1
-- without one, or in a replay) and whether the menus still run in step with
-- the other game (false once it has left the session).
nakama.setReady(true)
local both = nakama.ready()
local frame, in_step = nakama.sessionFrame()
-- Ends the netplay session as Esc in its menus does (its screens close, and
-- the script that opened it calls exitNetPlay()); start.lua calls it for
-- Exit and Forfeit after a match.
nakama.endNetPlay()
-- The player's rating and level for a game (the profile's game by
-- default): emits "rating" with ikemen_get_rating's answer (see Levels).
nakama.getRating()
-- How ranking works in a game (the profile's game by default): emits
-- "ranking_info" with ikemen_ranking_info's answer, or an error from an
-- older server (see How ranking works). Check nakama.getRankingInfo ~= nil.
nakama.getRankingInfo()

-- Online names (see Online names).
nakama.getAccount()
nakama.setAccountName("KAI")
nakama.setMatchNames("KAI", "ElPeleador", p1_user_id, p2_user_id)

-- Replay streams (see Replay streaming). How this client publishes the
-- streams of its next matches as the netplay host: enabled (default true),
-- delay in seconds (default Netplay.Rollback.ReplayBroadcastDelay) and info,
-- the match description sent to spectators. Without a table, the defaults.
nakama.setReplayPublish({enabled = true, delay = 3, info = {kind = "lobby", seq = 4}})
-- Replaces only the match description, for example once characters are chosen.
nakama.setReplayInfo({kind = "lobby", seq = 4, selection = selection})
-- The stream a spectator would start from: stream, segment, stage, match_info,
-- delay_frames, frame_rate, buffered_through, ready, ended, final_frame,
-- reset_reason, and transport: "p2p" while a watch link carries it,
-- "server" while the lobby relays it ("" before a header arrives).
local st = nakama.replayStatus()
-- Opens a direct watch link to the host of the lobby match this member
-- watches (current.player1; see Watching a lobby match). Returns at once
-- (true, or false and why); the stream keeps coming through the lobby until
-- the link carries it. stopWatchLink closes it.
nakama.startWatchLink(host_user_id)
nakama.stopWatchLink()
-- Starts the live replay of that stream: true when it started, false while
-- the stream is not ready yet (the engine then shows its spectator loading
-- screen and starts the replay once it is, unless wait is false). The caller
-- sets up the fight, as for a replay file. Raises an error when no stream has
-- arrived, the stream was withdrawn, or this game's content fingerprint
-- differs from the header's.
nakama.startSpectatorReplay({wait = true})
```

## Screenpack integration

All engine-rendered Nakama UI is motif-backed. The default motif defines a dedicated `[Nakama Info]` section and optional `[NakamaBgDef]`. Existing screenpacks remain compatible because the spectator loading screen falls back to `[Title Info]` `loading.wait` when the Nakama-specific loading text is unavailable.

The screenpack can style the replay loading screen through:

```ini
[Nakama Info]
title.text = NAKAMA
loading.text = BUFFERING REPLAY...
loading.progress.text = %d%%
loading.detail.text = %d SECONDS REMAINING

[NakamaBgDef]
; normal bgdef keys
```

`motifState("nakama")` reports whether the Nakama client is connected. `motifState("nakama_spectator_loading")` reports whether the engine is currently displaying the delayed spectator loading screen. `motifVar("nakama_info.*")` can be used by Lua-driven screenpacks to read or customize the motif values. The default status map includes `connected`, `matchmaking`, `matched`, `connecting`, `lobby`, and `spectating` entries.

The online lobby screens (lobby search, lobby settings and the lobby room) are drawn by `external/script/lobby.lua` from the screenpack's `[Lobby Info]` and `[LobbyBgDef]` sections. `[Lobby Info]` has built-in defaults, and a screenpack without `[LobbyBgDef]` gets its options or title background; the engine has no hardcoded lobby renderer. [lobby-screenpack.md](lobby-screenpack.md) describes the screens and their keys, and [Lobbies](#lobbies) describes how the server runs a lobby. A screenpack can also build its own lobby screens on the Lua API listed there.

### Online rematch coordination

The Kamekaze `ik_rematch.lua` module is extended for Nakama netplay. The post-match choices depend on ranked-set state:

**Unranked:**

```text
Rematch          both players must choose it -> new rollback gameplay session
Character Select  either player chooses it -> both return to character select
Exit              either player chooses it -> both leave the online session
```

**Ranked, set still in progress:**

```text
Rematch          both players must choose it -> new rollback gameplay session using the resolved VS snapshot
Character Select  either player chooses it -> both return to character select
Forfeit           the choosing player concedes the ranked set -> both return to the online menu
```

**Ranked, final match completed:**

```text
Play Another Set  both players must choose it -> reset the current set and return to character select
Exit              either player chooses it -> both leave the online session
```

The set result is tracked separately from GGPO rollback state. The choices end the match once it is over; a rollback session reports a match ended that way as quit, so the game takes the match's winner when the choice is applied (`external/mods/ik_rematch.lua`) and records it in the set. The netplay session goes on after such a match, with its menus in step (the screen after a ranked set, character select, a rematch), until Exit or Forfeit ends it (`nakama.endNetPlay`, in both games on the same frame). Each match starts without the previous match's choices. When a set has been decided, by its last match or by a forfeit, each player's game claims its winner with the server, which changes the two players' ratings once both claims agree (see [Ranked sets](#ranked-sets)), and both games show the screen after the set, which waits for the result (see [The screen after a ranked set](#the-screen-after-a-ranked-set)), before they go on. Starting another set resets the score and physical side assignment while retaining the same two matched players and negotiated ranked rules; the server records it as the session's next set. A new set does not carry forward winner-selection locks from the previous set.

The Nakama coordination match is retained between rounds; only the GGPO gameplay session is replaced. The P2P socket is also retained: each GGPO session opens a new channel on it and closes only that channel.

The previous versus-screen snapshot contains the resolved stage, team mode, character references, and palettes. A rematch reuses that snapshot and bypasses VS/order select. Ranked side-switching is applied after the completed match, so a rematch snapshot is transformed to keep each stable ranked-set player attached to their newly assigned physical side.

The server validates both rematch snapshots and requires them to agree before issuing the rematch decision. A malformed or mismatched snapshot falls back to Character Select.

The online menu returns through the existing `netplayversus` caller path; no separate hardcoded online-mode renderer is required.

### P2P primitive

The current Lua surface exposes:

```lua
nakama.startP2P(7500, "stun.example.net:3478")
nakama.stopP2P()
```

When the first argument is omitted, the engine uses `Netplay.Rollback.Port`. The port only matters to players who forward it; when it is taken (for example by a second instance on the same machine) the socket binds an ephemeral port instead. An empty STUN list uses the server profile's `stun_servers`.

This starts IPv4 host/server-reflexive candidate gathering and UDP hole punching. Signals carry the sender's and the intended peer's user ids; a lobby delivers each signal only to the member it names, the client drops a signal that names a sender other than the member the server says sent it, and only the paired player answers. Signals also carry each player's half of an X25519 key exchange. The secret it gives the two players, which nobody can work out from the signals (the server, which passes them on, could come between the players only by changing them), keys the sealing of every datagram between them, on every way (see below): AES-256-GCM, with one key for each direction. A datagram anyone else made, or a player's own sent back to it, does not open, so nobody else can complete the handshake, read what the players send, or add to it. The handshake is version 2 of the protocol (`IKEMEN-P2P/2`), which games from before the key exchange cannot complete; matchmaking and lobbies pair only games of the same build, so a game moving to this version gives its server profile a new `build`. After the handshake the socket stays open until `nakama.stopP2P()`; the netplay stream and GGPO use channels on it (`src/nakama_p2pmux.go`). GGPO receives its channel through `transport.NewUdpFromPacketConn`, the constructor described in `patches/ggpo-nakama-transport.md`.

#### The connection ladder

When the IPv4 path does not work, the handshake tries other ways to the other player, each added to the ones before (a way that has not worked yet may still work once the other player's game has started it too), and gives up after 30 seconds (`p2pDefaultTimeout` in `src/nakama_p2p.go`):

| From | Way | What it gets past |
|---|---|---|
| the start | the IPv4 path: host and STUN (server-reflexive) candidates, hole punching | most home routers |
| the start | IPv6 host candidates, on an IPv6 socket of their own | NAT altogether, where both players have IPv6: many mobile and newer networks do |
| 4 seconds, while no direct way works (or once the session runs on a relay) | a port the router forwards to the IPv4 socket, asked for with PCP, NAT-PMP or UPnP (`src/portmap`), offered as a candidate with the router's public address | a router that drops what nobody inside asked for, when it lets programs open ports (UPnP is on by default on most home routers) |
| 6 seconds after the other player's signal | the server's UDP relay, when the server runs one ([nakama/udp-relay](udp-relay/README.md)), then a relay over the realtime socket when the UDP relay did not carry the handshake within 3 seconds | every network where the server is reachable |

Direct ways come first, the relays are the fallback: a session on a relay keeps checking the direct routes (hellos every 250 ms for 30 seconds, then every 1.5 seconds, and its signal again every second, every 5 seconds after 30 seconds and every 30 seconds after a minute), and moves to a direct route mid-match once three pings in a row came back on it and its round trip is not much worse; the UDP relay likewise takes over from the websocket relay. A relay ranked below the route the session runs on is left 10 seconds later, unless the other player still sends game data on it. A route counts as working while the other player's data and its pongs arrive on it: when only one direction breaks, the side that still receives notices by the missing pongs, and both sides go back to a relay.

The relay is a match on the server that the two players join: the server forwards each datagram one sends to the other over their realtime sockets. On a server with this fork's modules it is the server's relay (`nakama/modules/ikemen_relay.lua`). Each game asks for it with the `ikemen_relay` RPC, naming the session's match (the matchmaker's session or the lobby) and the other player. The session or lobby checks that it paired the two (both matched into the session; in a lobby, the pairing playing now) and makes a relay match for them, or gives back the one it made for them while that still runs, so both games join the same match by its id. The relay admits those two players alone, each with one presence. It passes each player's relay datagrams to the other player only, and drops anything else: other messages, a datagram over 2 KB, and what a player sends beyond 300 datagrams and 64 KB a second (16 datagrams and 32 KB at once; a fight sends about 125 datagrams a second each way). The limits also keep what one tick passes on to a player well within Nakama's outgoing queue (`socket.outgoing_queue_size`, 64 messages), which closes the connection of a player it overflows. It ends when either player leaves it, and after 30 seconds without data. Nobody else can join it, so nobody else can send the players anything through it. Being an authoritative match, it passes on what arrived by each of its ticks, 60 a second (Nakama's most): each datagram waits for the next tick, about 8 ms on average and at most 17 ms each way.

A game asks for the server's relay only when the other player's signal says the other game does too (`server_relay`). Otherwise, with a game from before the server's relay, and on a server without the relay module (the RPC is then "not found"), both games use a Nakama relayed match instead. They create it with the same name, derived from the key exchange's secret, and Nakama gives a relayed match created with a name the id derived from that name, so the two meet without sending each other its id. A relayed match needs no module and no tick (Nakama forwards its data at once), but Nakama lists relayed matches and lets any signed-in player join one by its id. Such a player can neither read nor change what the players send (see below), but can send them a flood of their own, which the server forwards at once, and slow or break that relayed session (see [Current implementation boundary](#current-implementation-boundary)). A server whose relay RPC refuses the two players does not send them to a relayed match: the games ask again every 2 seconds until the handshake ends.

Either way, every datagram on the relay is sealed like any other, and the client takes the relay's data only from the paired player, whom the server names as its sender. The relay is not the client's match: the session's match or lobby stays what it was, and no message from a relay's match reaches the client's lobby or session handlers (`src/nakama_relay.go`). A relayed session sends its traffic, inputs and a few control packets, over the server, which adds the server's round trip to the players' own; rollback netcode hides most of it. The relay shares the realtime socket's output queue: a datagram is dropped, as a busy UDP socket would drop it, when the queue is three quarters full, so the client's own messages keep their room. A relayed session ends when the connection to the server does (the other player's game then falls silent, see below).

Every way carries the same datagrams, so the netplay stream and GGPO run on whichever completed the handshake (`src/nakama_p2ppath.go`). The handshake checks routes as ICE's connectivity checks do. A hello checks a route: it carries a nonce that names the address it went to, and the ack that answers it echoes that nonce. An ack counts only when it comes from that address, so it shows that the route works both ways, and a copy of it sent from anywhere else shows nothing. A hello that arrives from an address the game has not verified is answered, and also starts a check of that address: behind a NAT that gives each destination a port of its own, the address the other player's packets come from is one no signal named. A game completes the handshake on the first route it verified and sends on it, takes the other player's data only from verified routes, and moves from the relay to a UDP route when it verifies one. The other player's data arriving on a route the game has not verified is dropped, and has the game check that route (at most once every 75 ms): the other game may have moved there after this game's own check of it was lost. Completing the handshake does not end it: a game keeps answering, checking and, after 10 seconds, joining the relay until the other player's game sends its first data, which shows that game completed it too, and gives up if that does not come within the 30 seconds (or 10 seconds after its own completion). The rollback session takes an IPv4 peer address; on the IPv6 socket and the relay it gets the other player's IPv4 address, or a documentation address (TEST-NET-1), and the mux sends every datagram on the session's way whatever address it names.

The router is asked with PCP and NAT-PMP first, and with UPnP only when neither maps the port, so a router that speaks both does not open two ports. A port the router opened lasts 15 minutes, is renewed while the session lasts, and is removed when the session ends or the game exits, including through the scripts' `os.exit`; a request that went out without an answer, which the router may have granted all the same, is undone. The game never asks for a permanent UPnP mapping, which would outlive a game that crashed (a router that takes only those gets none), and a router whose own public address is private or shared (another NAT in front of it, as with carrier-grade NAT) gets no mapping, or has it removed again, since it would not help. Only the router is asked: PCP and NAT-PMP go to the default gateway where the system tells it (Linux, Windows, and Android where it allows it) and otherwise to the first and last address of each local network, and a UPnP answer counts only from that gateway, where the system tells it, and only when its description and control URLs are on the device that answered; redirects are not followed.

`nakama.status()` reports the ladder: `st.p2p_stage` is `direct`, `extras` (IPv6 and a router port as well) or `relay` (the relay as well), `st.p2p_route` is `direct`, `ipv6` or `relay` once connected, `st.p2p_route_name` names the route by kind (see [Connection telemetry](#connection-telemetry)) and `st.p2p_upgrades` counts its moves to a higher-ranked route (off a relay, or from the websocket relay to the UDP relay), and `st.p2p_error` is `old_peer` when the handshake ended because the other player's game is an older version. While the stage is past `direct`, the matchmaker's connecting screen says "Opponent found. Trying another way to connect..." (`online.text.found_other`); the lobby screens draw their own texts. The log names each step and the way the session connected over (`Nakama P2P: connected to the other player over relay ...`).

## Online sessions

`external/script/online.lua` takes two paired players from Nakama into IKEMEN netplay:

1. Connect to the profile's server and queue with `nakama.matchmake`.
2. When the matchmaker pairs the player, the engine joins the pairing's match. Both players start `nakama.startP2P` and wait for the handshake.
3. `nakama.enterNetPlay()` starts the netplay session over the P2P socket. The first user in the matchmaker's result hosts; Nakama sends the same order to both players.
4. From `connected()` on, the flow is the one Host Game and Join Game use: `synchronize()`, then the netplay menu. When the session ends, the player leaves the match and the P2P socket closes.

A session's `mode` is `ranked`, `unranked` or `tournament`. The tournament server makes a `tournament` session for one online tournament set when both players are ready (see [Tournaments (phase 3): online sets](#tournaments-phase-3-online-sets)); the games join it by its match ID, not through the matchmaker. It follows the set as a ranked session does (a departure or a forfeit choice mid-set is a forfeit; "Play Another Set" resolves exit), but writes nothing ranked: no set record, no replay, no rating. Test AI turns only a ranked session into an unranked one; a tournament session keeps its mode.

### Quick match rules

Before a quick match search (the `onlinematch` menu item), the match settings screen asks the player for the rules they want to play by: rounds to win, round time, life, game speed, draw games, auto-guard, guard break, dizzy and red life (the screen is described in [lobby-screenpack.md, Match settings](lobby-screenpack.md#match-settings)). Each rule is **Any** (the default) or a value. The screen remembers the last choices (`save/lobby.json`). Ranked searches do not choose rules: ranked play follows the server's rules (see [Ranked rules](#ranked-rules)); their screen asks only whom to meet (see [Ranked matching scope](#ranked-matching-scope)). The command line's `-nakama-match unranked` uses `-rounds`, `-time` and `-draws` as the player's rules, without the screen.

How the rules find players who agree, and reach both games:

1. The ticket carries each rule the player set as a numeric property, `qm_<rule>` (`qm_rounds`, `qm_time`, `qm_life`, `qm_game_speed`, `qm_max_draw_games`, `qm_auto_guard`, `qm_guard_break`, `qm_dizzy`, `qm_red_life`; on/off as 1 or 0; values clamped as the ranked rules are), and its query keeps away tickets with another value of that rule: `-properties.qm_rounds:<2 -properties.qm_rounds:>2`. A ticket without the property (Any, or an older game) is not kept away, so a player with Any meets players with any values. Two tickets with different values each keep the other away, so they never meet, whichever ticket's query Nakama checks (its `matchmaker.rev_precision` is false by default, which may check only one).
2. Every ticket of this game carries `qm_client = 1` (it plays by these rules); a ticket with rules also carries `qm_rules = 1` and asks for `+properties.qm_client:1`. As an older game's query accepts any ticket, the `MatchmakerAdd` hook adds `-properties.qm_rules:1` to the query of a ticket without `qm_client`, so an older game, which would host by its own options, does not meet a player who chose rules. It passes the `qm_*` properties and clauses of unranked tickets on untouched, and takes them out of ranked tickets.
3. When two tickets are matched, both games work out the session's rules from them (`quickMatchRulesOf` in `src/netplay_quickmatch.go`): a rule one player set is played by that value, a rule both left at Any by the host's own option. Should two different values ever meet, the first ticket's value wins (its player hosts). `nakama.status().match_rules` gives the result, and `online.lua` hands it to `setNetplayMatchRules(rules, 'quick match')` before `synchronize()`, so the host sends the rules in place of its options and both games play by them. A guest whose host does not apply them (an older game) logs it and plays by the host's settings.

On an older server (without this hook), tickets keep their `qm_*` properties and clauses, so players with different values still never meet; a player with rules may then meet an older game, which hosts by its own options when it is the first player. An older game on a new server meets players with Any only.

The old host/join P2P has the same screen before hosting (the `serverhost` menu item), where each rule is **Default** (the host's own option) or a value; the host's choices go through `setNetplayMatchRules(rules, 'host menu')` and both players play by them. Joining has no screen: the host decides. `-ip` on the command line keeps using `-rounds`, `-time` and `-draws`.

### Ranked matching scope

Before a ranked search (the `onlineranked` menu item), the same screen asks one thing, **Matching**: **Near my level** (the default) or **Open**. The screen remembers the choice (`save/lobby.json`, `ranked_matching`); a screenpack without the screen's `matching` or `confirm` item, `-menu` and `-nakama-match ranked` search near. The game puts the choice in its ticket's `elo_scope` string property, `near` or `open` (`nakama.matchmake('ranked', {matching = 'open'})`), outside the ticket's query.

The server decides what it means (`before_matchmaker_add` in `ikemen_matchmaker.lua`), by the game's ranking settings (`matching`, see [Matching windows](#matching-windows)):

- **Near** pairs the player with players whose rating is at most `matching.near_range` from theirs: 200 by default, wide enough that the players of a small server find each other, close enough for fair sets (200 apart, the favourite is expected to win 76% of sets). The ticket's own `elo_range` is ignored. Under Glicko-2 with `matching.widen_by_rd` (the `glicko2` preset), the window is the player's rating deviation when that is wider, up to `matching.max_near_range` (600): a new player (RD 350) searches 350 either way.
- **Open** has no level limit, unless `matching.open` is `false`: then open searches are near searches.
- A ticket without `elo_scope` (an older game) keeps the window it asks for, its `elo_range` (100 from older games) clamped to `matching.max_old_range` (1000), as before.

The window is always on the matchmaking rating (`rating` in the record), never on the score the leaderboard sorts by.

The window is mutual whichever ticket's query Nakama checks (`matchmaker.rev_precision` false, its default, checks only one): the hook writes every ranked ticket's window into its numeric properties `elo_lo` and `elo_hi` (open: 0 to 1,000,000,000; Elo below 0 counts as 0) and gives it a query that asks for an opponent whose Elo is in its window and whose window holds its own Elo:

```
+properties.elo:>=800 +properties.elo:<=1200 -properties.elo_lo:>1000 -properties.elo_hi:<1000
```

So a near player is never paired with someone outside their window, even when it is an open player's ticket that Nakama checks, and two open players meet whatever their levels. An older server ignores `elo_scope`: every search is near, with the window the game sends (100).

The hook also writes what the opponent's game shows once the pair is found into every ranked ticket: the string properties `rank_name` (the player's online name), `rank_level` (their level as text), `rank_label`, `rank_title` (the title they hold, when any) and `rank_tier` (their tier, or `Placement 2/5` while placing), and the numeric `rank_step` (their tier's step from 0, the apex tiers above the others, -1 while placing). `rank_tier` and `rank_step` come only in a game with tiers. It first deletes every `rank_*` property a game sent, so these are always the server's. They are not in the query, so they change no pairing, and older games ignore them.

A server can make losing to a much weaker player cost less (at most K / 2): see the upset rule in [Claims and ratings](#claims-and-ratings).

### Region priority

Quick match and ranked searches look for players close to the player first. The player's region is the `region` of the server profile in use (a region row, see [Regional servers](#regional-servers-the-signed-server-list)). A search has three stages:

1. **Own region**: only players of the same region, for `own_seconds` (20 by default).
2. **Nearby**: the own region and its nearby regions, for `nearby_seconds` more (20).
3. **Worldwide**: anyone, until a pair is found or the player cancels.

The player chooses on the match settings screen's REGION item (see [lobby-screenpack.md, Match settings](lobby-screenpack.md#match-settings)): **My region first** (the default, the stages above) or **Open** (worldwide from the first second). The choice is kept per mode in `save/lobby.json` (`region_search`); a screenpack that hides the item, `-menu` and `-nakama-match` search my region first. The game passes it as `nakama.matchmake(mode, {region_search = 'open'})`. Ranked searches keep their level window (see [Ranked matching scope](#ranked-matching-scope)) in every stage: the region narrows whom they meet, never widens it.

The regions are a game-neutral table (`nakama/hostproto/regions.go`, with a copy in `ikemen_regions.lua` that a test keeps equal):

| Id | Label | Nearby (as listed) |
|---|---|---|
| `us-west` | NA West | us-east, latam, oce |
| `us-east` | NA East | us-west, latam, eu |
| `latam` | Central America | us-east, us-west, sa |
| `sa` | South America | latam, us-east |
| `eu` | Europe | me, af, us-east |
| `me` | Middle East | eu, sas, af |
| `af` | Africa | eu, me |
| `sas` | South Asia | me, sea |
| `sea` | Southeast Asia | asia, sas, oce |
| `asia` | East Asia | sea, oce, us-west |
| `oce` | Oceania | sea, us-west, asia |

Nearby means the symmetric closure of that column: when one region lists another, each is nearby to the other (so `us-east` also has `sa`, and `us-west` also has `asia`). Pairing is mutual, so a one-sided entry would never pair before worldwide. A region outside the table (a custom id) has no nearby regions: its nearby stage is its own region.

**How it works.** Nakama's Lua runtime cannot change a ticket once added nor tell how old it is (a matchmaker override is Go only), so the game runs the stages: when a stage starts it removes its ticket, waits for the server's answer, and adds a wider one (`src/nakama_search.go`). A match found for the old ticket in between is kept and no new ticket is sent; a remove that fails while the old ticket is still matched is not an error. The game sends its inputs as string properties outside its query: `region` (as before, with `+properties.region:<id>` in the first ticket's query, which older servers use), `region_client = 1`, `region_search` (`priority` or `open`), `region_stage` (`own`, `near` or `world`) and `region_search_id` (the same on every ticket of one search).

The server writes every region term itself (`before_matchmaker_add` in `ikemen_matchmaker.lua`, through `ikemen_regions.lua`). It first deletes every other `region_*` property and every `properties.region*` clause, so a game can neither forge a term nor keep the old clause. Then:

- every ticket gets `region_is_<group> = 1` (the region's key, `us_west` for `us-west`, or `custom` for a region outside the table or none) and the clauses `-properties.region_lock:<c -properties.region_lock:>c -properties.region_no_<group>:1`, where `c` is a number made from the region id;
- an own-stage ticket also gets `region_lock = c` and `+properties.region:<id>`;
- a nearby-stage ticket also gets `region_no_<key> = 1` for each table region outside its set (and `region_no_custom = 1`), with `-properties.region_is_<key>:1` for each of them in its query;
- a worldwide or OPEN ticket gets nothing more.

So pairing is mutual whichever ticket's query Nakama checks (`matchmaker.rev_precision` is false by default): an own-stage ticket asks for its own region, and every other ticket refuses it unless its lock is their own number; a nearby ticket refuses the regions outside its set, and their tickets refuse it. A `-` clause never excludes a ticket that lacks the property, so a worldwide or OPEN player meets anyone whose own stage allows it, and never pulls a My region first player out of their region before that player's own wait runs out.

**Timing.** Nakama's `matchmaker.interval_sec` (15 s by default) quantises the stages: with the default waits, nearby players pair from about 21-36 s and worldwide from about 41-56 s. A server runner may lower `interval_sec` in their Nakama config; that is their choice.

**Settings.** The server runner sets the stages with `IKEMEN_REGION_MATCHING` in Nakama's `runtime.env`, a JSON object (read at start, so a change needs a restart):

```yaml
runtime:
  env:
    - 'IKEMEN_REGION_MATCHING={"own_seconds": 20, "nearby_seconds": 20, "open": "allowed", "old_games": "open"}'
```

| Field | Default | Meaning |
|---|---|---|
| `own_seconds` | 20 | Seconds of own region only, 0 to 300. 0 starts at the nearby regions. |
| `nearby_seconds` | 20 | Seconds of own and nearby regions, 0 to 300. 0 goes from the own region straight to worldwide. Worldwide starts at `own_seconds + nearby_seconds`. |
| `open` | `allowed` | `allowed`: the player chooses. `off`: OPEN searches run as My region first, and the server times every search itself (below); a player who chose OPEN sees "(server rule)" after the own and nearby lines. `only`: every search is worldwide from the start; the game says "Players worldwide (server rule)". |
| `old_games` | `open` | Games released before region priority (no `region_client`): `open` meets anyone (worldwide terms), `region` keeps them in their own region for good, as before. Either way their tickets carry the mutual clauses, so they never pull a My region first player out of their region early. |

A number is floored and clamped; a wrong type, an unknown field or an unknown value gives that field's default; a value that is not JSON gives the defaults. The server's log says so when it starts, then states the settings (`ikemen regions: ...`). There are no per-game settings: each game runs its own server.

With `allowed` or `only` the server keeps no state and trusts the stage a game asks for, because widening early is no more than choosing OPEN. With `off` it keeps when each player's search started (Nakama's local cache, per user and search id) and never allows a stage before its time, with 5 seconds of grace for latency; when that entry is lost, the next ticket starts again at the own region. This holds every ticket that says it is from a game with region priority and has a region. Two kinds of ticket search worldwide at once whatever `open` says: one without a region (a server with no region, group `custom`), and one without `region_client` (an older game) while `old_games` is `open`. A modified game could send either to skip its own wait, so a server runner who needs `off` to hold every player also sets `old_games` to `region` (older games then stay in their own region for good). Either way such a ticket meets only players whose own stage allows it: the mutual clauses keep it from pulling a My region first player out of their region early. A pair found deletes both players' entries, and the log has `ikemen matchmaker: pair regions <a>/<b> stages <x>/<y>`.

**`ikemen_region_info`.** The game asks for the settings before its first search on a server (a player's session; 30 calls a minute): `{}` → `{"version": 1, "own_seconds": 20, "nearby_seconds": 20, "open": "allowed", "enforced": false}`. A server without the RPC (older modules) answers that it is not found: the game then sends one ticket, as before, and the REGION choice is ignored. Any other error (a timeout on a slow link, say) uses the default waits, asks for the settings again at each stage, and after the default worldwide stage asks for worldwide again every 20 s, up to 600 s (the longest waits a server can set): a server under `off` with longer waits widens the search by its own clock, so the search still reaches worldwide.

**Compatibility.**

| Game \ server | Older modules | New modules |
|---|---|---|
| Older game | Unchanged. | Worldwide terms (`old_games: open`), or its own region for good (`region`). |
| New game | One ticket with `+properties.region:<id>`, as before; the REGION choice is ignored. Older servers have one region per host and port, so nothing is lost. Region labels, region rows and the time-zone guess still work. | The stages. |
| New game, profile without a region (an added server) | One ticket, as before. | One ticket; the server gives it worldwide terms in group `custom`. |

Old and new games meet only when their `build` strings match (`+properties.build` is in every query). Deploy the modules first, then the game, then the region rows in `servers.json`. The test AI (`-netplay-ai`) searches with one ticket, as before.

### Netcode

IKEMEN GO has two netcodes. With delay-based netcode, each game waits for the other's input before it runs a frame, so a slow connection delays every frame. With rollback netcode (GGPO), each game runs on at once with a guess of the other's input and corrects the frames it guessed wrong when the input arrives. The Netcode option (Netplay Settings, `Netplay.RollbackNetcode`) chooses between them for Host Game and Join Game, and both players must have chosen the same one.

Online play through Nakama (quick match, ranked match and lobby matches) always uses rollback netcode, whatever each player's Netcode option says, and the two players' options are not compared. Its fights are always saved as match replays (see [Match replays](#match-replays)). The Options screen says so (Netcode (Online): Always Rollback). Host Game and Join Game are unchanged.

The fork's AI that learns from earlier fights by case-based reasoning and takes over CPU opponents with moves it has proved better than their own AI (the CBR AI, see [About this fork](../README.md#about-this-fork)) never runs in a netplay session: it is inactive in every online match, ranked or not, and in Host Game and Join Game. It learns from online matches only through their replays, outside the session: a replay played from WATCH MODE > REPLAY, or a lobby match watched as a spectator (see [Watching a lobby match](#watching-a-lobby-match)), when the Learn From Replays option is on (as it is by default).

### Test AI (online tests)

For online tests without anyone at the keyboard, a game launched with `-netplay-ai <level>` lets the engine's CPU AI play its characters in a netplay session: Quick Match, a lobby match, or Host Game and Join Game. Level `1` to `8` is the CPU level; `0` means a person plays and joins as a tester, to face a test AI. It is a launch flag only: there is no menu item and no `config.ini` key. Any other value makes the game exit with code 2. The AI is the engine's CPU AI and the character's own AI (`AILevel`); the CBR AI stays off in netplay, as above.

The AI runs inside the simulation, so both games run that player as CPU at the same level. They agree on it in the session handshake (`src/netplay_testai.go`), before the first frame, and the level is part of the rollback state from then on. Rollback, match replays and the match-end sync stay deterministic. Each game logs one line per session, for example `Netplay test AI: on (host: CPU level 8, guest: a person; allowed by the server)`. The players the AI drives have `TEST AI` in front of their name on the fight screen (or `CPU`, when the lifebar's name font cannot draw `TEST AI`), on both games and for spectators, and a line at the bottom left of the fight screen says `TEST AI: P1 level 8` in the engine's own font, whatever the lifebar and its fonts show. The Quick Match "found" screen says `Opponent: TEST AI (level N)` or `Opponent: tester`, and lobby member lists and the lobby list show `TEST AI` and `TESTER` tags.

Who may use it:

- **Host Game / Join Game (no server):** only when both games were launched with `-netplay-ai`. With one flag only, both games stop at synchronize with "Test AI needs both games started with -netplay-ai". A game with the flag facing an older game says the other game is an older version.
- **Nakama:** only accounts the server runner allows (below). The game asks the server first (the `ikemen_test_ai` RPC) and searches or joins only when the server says yes. The server writes each tester's level into the matchmaker ticket (`test_ai`) or the lobby member list, over anything a game sent, and both games check in their handshake that each side's level is exactly what the server wrote. The matchmaker's matched hook checks the pair's tickets again before it makes the session, and the server refuses Nakama parties, whose tickets would go around the ticket hook (the game never uses parties). A game reads `test_ai` only from a match the matched hook made (one with a match ID). So a game cannot turn test AI on by itself, and the other player's game always knows.
- **Ranked: never.** The Ranked menu and `-nakama-match ranked` refuse with the flag, the matchmaker refuses a ranked ticket that asks for it, a matched pair with a tester is always unranked, the session never records a ranked set for it, and the game never claims a ranked result in a session with test AI.

**For server runners.** Two `runtime.env` values decide it (Nakama reads them when it starts, so a change needs a restart):

| Value | Meaning |
|---|---|
| `IKEMEN_TEST_AI_USERS` | Comma-separated Nakama user IDs of the accounts that may use test AI (spaces are ignored). |
| `IKEMEN_TEST_AI` | `on` (the default; also `true`, `yes`, `1`): the accounts in the list may. `off` (also `false`, `no`, `0`): nobody may, whatever the list says. `all`: every account may; Nakama's log warns about it once. Use `all` only on a private test server. Any other value turns test AI off, with a warning in Nakama's log, so that a typo never leaves it on. |

With neither set, nobody may use test AI and the matchmaker changes no ticket, so a server without testers works exactly as before. A tester finds their account ID on the game's refusal screen ("This account may not use test AI on this server. Account ID: …"); the game's log does not name it, since logs get pasted into public bug reports. You can also find it in the Nakama console. For example, on a scratch Nakama:

```
nakama ... --runtime.env "IKEMEN_TEST_AI_USERS=<user id 1>,<user id 2>"
```

In Quick Match, testers meet only other testers: the matchmaker gives testers' tickets `+properties.test_pool:1` and, while test AI is allowed for anyone, other unranked tickets `-properties.test_pool:1`, so they never meet whichever ticket's query Nakama checks. In lobbies, a test AI (level 1 to 8) shares a lobby only with testers: it cannot join a lobby with members who are not testers ("Test AI cannot join a lobby with players who are not testers"), and they cannot join a lobby with a test AI in it ("This lobby has a test AI: only testers may join"). A person testing (level 0) may join any lobby. So a player is never paired with a CPU without choosing to, and everyone who watches a test AI's match runs a game that knows test AI. The lobby list shows `[TEST AI]` after the name of a lobby with testers, and the member list, the current match and the next pair show `TEST AI` and `TESTER` tags. A lobby join with test AI from an account that is not allowed is refused. The lobby keeps the pair's levels when their match starts, so that both games check the same values even if a player joins again meanwhile, and it relays a stream header only when its `test_ai_players` are that pair's levels.

**For developers.** Two games with the flag play each other by themselves:

- **Quick Match:** allow both accounts on the server, then launch both games with `-netplay-ai 8` (or one with `0` to play against it) and pick Quick Match. Or use the command line: `-nakama-match unranked -p1 kfm -p2 kfm -netplay-ai 8`.
- **Lobby:** create and join with the flag. A third game can watch with `-netplay-ai 0` (an allowed account): a game without the flag cannot join a lobby with a test AI.
- **Host Game / Join Game:** `-ip` with `-netplay-ai` on both games. No server permission is needed.
- Add `-netsim 4g` (or another profile) to one game to force rollbacks. A good run has no `Rollback desync detected`, `Synchronization error` or `Netplay synchronization failed` in either log, and the match replays of both games play back to the same results.
- **Offline first:** with `Netplay.Rollback.DesyncTestFrames` above 0 in `config.ini` (and `Netplay.Rollback.DesyncTest = 1` to stop on an error), an offline match at any game speed (for example quick VS: `-p1 kfm -p2 kfm -rounds 2 -netplay-ai 8`, without `-p1.ai`/`-p2.ai`) runs GGPO's rollback sync test, and `-netplay-ai <1-8>` makes the CPU AI play both input slots at that level, so the sync test checks that the AI re-simulates the same, with no other game. Without `-netplay-ai`, players 1 and 2 play on their own controllers. The log says `Rollback sync test: test AI level N drives both input slots`.

Compatibility:

| Case | What happens |
|---|---|
| A game with a CPU level and an older game | Both stop at synchronize: the older game says "Sync config version mismatch", the new one that the other game is an older version. No frame runs. |
| A person testing (level 0) and an older game, online | They play: no CPU runs, and the tester's game sends the old handshake version (with fields older games ignore). Over Host Game / Join Game the new game stops, as both games need the flag there. |
| A game without the flag and an older game | Unchanged: the same handshake version as before, with one field older games ignore. |
| A game with the flag on a server whose modules predate test AI | The game says "This server does not offer test AI." and does not search or join. |
| A spectator with an older game | It cannot join a lobby with a test AI (see above). Stream headers with `test_ai_players` are version 2; newer games refuse a version above the ones they know. |
| A session replay file of a session in which a CPU played | Format version 3. Older engines refuse it. A session with only a person testing stays format 2. |
| A match replay file of such a match | Version 3. Older engines refuse it ("saved by a newer version of the game"). A ranked session never keeps a stream header with `test_ai_players`. |

### The screen after a ranked set

In a ranked search, the searching screen also shows the player's level (`Power level 9,001`, see [Levels](#levels)), which the game asks the server for when the player queues, then their tier (`Gold II`) or how far their placement sets are (`Placement 1/5`) on a server whose ranking has them (see [Tiers](#tiers) and [Placement](#placement)), then the title they hold (`God of Destruction`, see [Titles](#titles)), if any. The screen has at most 6 lines (`online.searchLines`), a late result's lines included (below): the title, then the tier, give way to it. Once a pair is found, a ranked search shows the opponent, from what the server wrote into their ticket (see [Ranked matching scope](#ranked-matching-scope)): `Opponent found: KAI`, then `Power level 10,840 Super Saiyan` (their level and tier). With an older server it shows "Opponent found. Opening a connection..." as before.

After the last match of each ranked set, each game claims the set's winner with the server (see [Claims and ratings](#claims-and-ratings)), and a screen waits for the set's result. Between fights, the two games run a netplay session's menus in step: each frame runs on both players' input bits, which the games send each other, so both run the same frames on the same inputs. A screen that waits for something one game learns from the network cannot end when that one game learns it: the other game would go on alone, out of step. Each game has one more bit in what it sends, the *ready* bit, which is not a key and never acts as one. A game raises it once it has its final answer about the set: the server's answer to its claim, or the server's notification of the result (or at once, when it sent no claim). The screen ends on the first frame on which both games' bits are up, which both games see on the same frame, or after 600 frames (10 seconds), which both count alike. Until its own answer has come, it shows "Reporting the result..."; then "Waiting for the other player's result...".

Then each game shows its own result for 240 frames (4 seconds), at most 4 lines: who won the set; the player's level before and after it (`Power level 9,001 -> 10,840 (+1,839)`); on a server with tiers, a line when the tier changed (`Placed in Silver II!`, `Promoted to Gold III!` or the tier's own announcement such as `You transformed into Super Saiyan!`, `Demoted to Silver I`) or while placing (`Placement set 2 of 5`); on a server with titles, a line with the title the player holds (`God of Destruction`), has just earned (`New title: God of Destruction!`, or `Title earned: Giant Slayer!` for a kept title), or has just lost (`Title lost: God of Destruction`); and, when the two lines before left room, a win streak of 3 or more (`5 wins in a row!`, `online.streakMin`). Or it shows that the result is disputed (or void, or refused), or, without an answer yet, "The result is still being reported; it will show when it arrives". If the other player leaves the session during the wait (the session ends), the game waits alone for its own answer, until 10 seconds have passed since the screen began. A result that comes later is printed to the log, and shows on the next screen the game draws itself, as "Last ranked set: ..." under the screen's own text: the ranked search screen, the menu with the online items, or the screen after the next set. It is not drawn over fights.

The texts are `online.text` entries of `external/script/online.lua` (`searching_level`, `searching_tier`, `searching_placement`, `searching_title`, `found_ranked`, `found_retry`, `ranked_reporting`, `ranked_waiting_other`, `ranked_pending`, `ranked_won`, `ranked_lost`, `ranked_level`, `ranked_placed`, `ranked_promoted`, `ranked_demoted`, `ranked_placement`, `ranked_title`, `ranked_new_title`, `ranked_title_earned`, `ranked_lost_title`, `ranked_streak`, `ranked_disputed`, `ranked_void`, `ranked_refused`, `ranked_last` and others), which a screenpack or module can replace; the engine's default font for these screens (`f-6x9`) draws ASCII only, hence `->` for the arrow. `online.rankedWaitFrames`, `online.rankedWaitSeconds` and `online.rankedResultFrames` hold the lengths. Under the menu with the online items, a late result shows its first 3 lines (`online.menuLateLines`). A session's replay (see [Session replays](#session-replays)) records the ready bits with the inputs, and they do not act as keys when it plays either; its playback does not show this screen, since a replay has no ranked set (nor the online rematch choices, which come from the server).

A screenpack adds the entry points as title menu items (the third one opens the lobby screens, see [Lobbies](#lobbies), the fourth the ranked leaderboard, see [Rankings](#rankings)):

```ini
menu.itemname.menunetwork.onlinematch = QUICK MATCH (ONLINE)
menu.itemname.menunetwork.onlineranked = RANKED MATCH (ONLINE)
menu.itemname.menunetwork.onlinelobby = ONLINE LOBBIES
menu.itemname.menunetwork.onlinerankings = RANKINGS
```

For testing, `-nakama-match unranked` (or `ranked`) with the quick-VS options (`-p1`, `-p2`, `-s`) does the same as `-ip`, with the opponent found by matchmaking. With `-ip` or `-nakama-match`, the `-rounds`, `-time` and `-draws` flags are the session host's rules, which both games play by; a guest's are not used, and a ranked session plays by the server's rules (see [Ranked rules](#ranked-rules)). `-nakama-stun host:port,...` overrides the STUN list. A ranked quick match plays one match, the first of its set: on a server whose ranked rules have `best_of` 1 (see [Ranked rules](#ranked-rules)) that match decides the set, and the game claims the set's winner with the server and shows the screen after the set (with `-loadmotif`; without it the window stays blank), which waits up to 10 seconds as in the menus and then shows the result for 4 seconds (`online.rankedResultFrames`), so the game quits up to about 14 seconds after the match; it prints the set's result (`Ranked set <set ID>: You won the ranked set. Power level 9,001 -> 10,840 (+1,839)`) when it has come. A claim still without a final answer goes again at the game's next start. A longer set is not claimed: the player who quits first while the other is still in the session is noted as having left early, and once `IKEMEN_RANKED_CLAIM_MINUTES` have passed the set is disputed (`claim_timeout`), so it shows in the moderators' list (see [Ranked sets](#ranked-sets)).

Lua API used by the flow, also used by the lobby screens:

```lua
local st = nakama.status()
-- st.connected, st.matchmaking, st.match_id
-- st.p2p: none | connecting | ready | failed | closed
-- st.p2p_stage: direct | extras | relay (the connection ladder's latest step)
-- st.p2p_route: direct | ipv6 | relay once connected, "" before
-- st.p2p_route_name: the route by kind (direct-host, direct-vpn, direct-srflx, direct-prflx,
--   direct-predicted, direct-router, direct-ipv6, relay-udp, relay-ws), "" before
-- st.p2p_upgrades: moves to a higher-ranked route (a relayed session that found a direct path)
-- st.p2p_error: old_peer when the other player's game is an older version, "" otherwise
-- st.netplay: none | connecting | connected | failed
-- st.host and st.peer once the pairing is known; st.error, st.netplay_error
-- st.peer_rank: in a ranked pairing, what the server wrote into the other
--   player's ticket (rank_name, rank_level, rank_label, rank_title, rank_tier,
--   rank_step); nil otherwise (see Ranked matching scope)
-- st.rtt_ms: last server round trip measured by nakama.ping() (see Lobbies), -1 until known
-- st.region, st.game, st.build: from the server profile
-- st.region_label: the region's name (the profile's region_label, else the
--   region table's label, else the id)
-- st.search_stage: own | near | world while a region search runs, "" otherwise
--   (an older server, a profile without a region); st.matchmaking stays true
--   while the game replaces its ticket between stages
-- st.search_forced: the server's rule when it overrides the choice: only (every
--   search worldwide), or off when the player chose OPEN (it runs as My region
--   first), "" otherwise (see Region priority). search_stage is the stage the
--   server gives the ticket as far as its rules tell (under off, no wider than
--   its clock allows)
-- st.watch_links: lobby members this client, as a match's host, sends the stream to directly

nakama.setPairing(peer_user_id, is_host[, {player1 = level, player2 = level}]) -- a lobby pairing, before startP2P; the table: the test AI levels of the lobby state's current pairing
-- The match rules the next session applies when this game hosts it (a
-- lobby's rules; see Lobbies, Settings), used once; nil clears them. A
-- ranked session plays by the server's rules instead.
setNetplayMatchRules({rounds = 2, time = 99, life = 100}, 'lobby')
-- Match rules for local matches (a tournament setup's sets): applies them to
-- the game's options in memory, keeping the options it changed; nil puts
-- them back. Returns whether anything changed. Refused (an error) while a
-- netplay session's rules apply. Saving the options writes the player's own
-- values, never these.
applyLocalMatchRules({rounds = 2, time = 60})
applyLocalMatchRules(nil)
nakama.enterNetPlay()                    -- or enterNetPlay(is_host)
nakama.clearError()
```

A lobby match takes the same steps with the pairing the lobby announces; [Lobbies](#lobbies) describes it.

Connection behaviour:

| Situation | Result |
|---|---|
| Both players behind typical home routers (NAT with a WAN firewall) | Connects directly, within the first seconds |
| One player behind such a router, the other with a public address | Connects directly |
| One player behind a symmetric NAT (random port per destination), the other reachable by anyone (a public address, a forwarded port, a router port the ladder opened, or a full-cone NAT) | Connects directly: the other player's game checks the address the first player's packets come from |
| One player behind a symmetric NAT (random port per destination), the other behind a port-restricted NAT | The direct path fails; connects over IPv6 or a router port when one works, else over the relay, about 10 seconds after the start |
| Both players behind conntrack NATs without a WAN firewall | The direct path fails (the first player's packets reach the other NAT before that player has sent anything, and the NAT then moves the other player's mapping to a new port); connects the same way as above |
| No way works, the relay included | Fails after 30 seconds with "Could not open a connection to the other player, either directly or through the server." |
| The other player's game speaks version 1 of the handshake (a copy from before the connection ladder) | Fails at once with "The other player's game is an older version." (`online.text.p2p_old`; a lobby is told `p2p`); the older game itself gives up after its own timeout |
| A player quits or crashes during the session | The other side's session ends within about 8 seconds (1 second when the player leaves normally) |
| The server stops, or the connection to it fails, during the session | A session on a UDP path goes on over it, which the game keeps with the session's match, so that both games take the same steps whether one or both lost their connection (the next fight runs over the P2P path too). A session on the relay ends, as when the other player quits. The online rematch choices go through the server: a game without the connection cannot send its choice after a match, and the decision does not reach it. Claims of ranked sets are sent again (see [Claims sent again](#claims-sent-again)). The session's end leaves the match. |

The NAT rows were tested in a Linux network-namespace NAT lab with two games playing a quick match. The symmetric NAT was nftables `masquerade fully-random`, the conntrack and port-restricted NATs plain `masquerade`, the WAN firewall an input chain that drops what was not asked for, and a port-preserving `snat` that forwards everything to the player stood for a player anyone can reach. The first row and the symmetric-and-reachable row (both ways round) connected directly; the symmetric-and-port-restricted row and the conntrack row connected over the relay 10 seconds after the start; each match ended with the same result in both games. The engine before the ladder failed the two relay rows.

## Ranked sets

A ranked session is the session the matchmaker makes for two players who queued for a ranked match (`nakama.matchmake("ranked")`, RANKED MATCH in the online menu). Its players play best-of-N sets by the server's rules (see [Ranked rules](#ranked-rules)): the set length, side switching and winner-keeps-selection, and the rules of each match (rounds, time, life and so on). The players' queries pair only tickets of the same game, build and region; the server makes an unranked session of a pair whose tickets differ in game, build, set length or ranked generation (which can meet when the server checks only one ticket's query, Nakama's `matchmaker.rev_precision` being false by default), and the games then play it as an unranked session. Ratings change once per set, never per match: a set is one rated result.

The server does not watch the fight. It learns a set's result from the players' games, and keeps both players' replays of the set so that its moderators can watch the set when the players disagree. It does not replay them itself.

### The set's record

When the matchmaker makes a ranked session (`ikemen_matchmaker.lua`), the server records the session's first set: the game, the build, the set's length (`best_of`), the match rules it is played by (`rules`, see [Ranked rules](#ranked-rules)), the two players (user ID and username) in the matchmaker's order, which every player receives too (the first player hosts the netplay session and starts on side 1), the time it was created, and the status `open`. When both players choose Play Another Set (see [Online rematch coordination](#online-rematch-coordination)), the session records the next set. A set's ID is the session's match ID for its first set, and `<match ID>#<n>` for its n-th set.

| Status | Meaning |
|---|---|
| `open` | The set is being played, or waits for its players' claims. |
| `settled` | Both claims named the same winner, or a moderator settled the set: the ratings changed, once. |
| `disputed` | The claims named different winners (`reason`: `claims_disagree`), or a claim did not come in time (`claim_timeout`): only one player claimed, or nobody claimed after a player had left a set whose matches had started. A moderator decides. |
| `void` | No result: nobody claimed in time, and either nobody left before the set was decided or none of its matches had started (`no_claims`); or a moderator voided it (`moderator`). The ratings do not change. |

The record also notes the claims, the players' results once the set has settled (`results`, by user ID: `won`, `label`, `rating_before`, `rating`, `level_before` and `level`, the Elo ratings and levels before and after the set, the levels and their label as the server's level settings made them then), a player who left the session before the set was decided (`left_early`: such a set ends disputed when only the other player claims it, and a moderator decides; the session counts a set as decided when a player's choice after a match says it was the set's last, when a player forfeits, when both choose another set, or once both have claimed it, so this is the games' account, not proof), whether a match of the set started (`played`), when the set ended (the end of the session, or for an earlier set, the start of the next one), the replays kept, the winner, who settled it (`players` or `moderator`) and a moderator's note.

### Claims and ratings

When a set has been decided, by its last match or by a forfeit, each player's game claims its winner (`nakama.submitRankedSet`, called by `external/script/start.lua`; it sends the claim again until the answer is final, see [Claims sent again](#claims-sent-again)), with the `ikemen_submit_result` RPC and the player's session:

```json
{"match_id": "<the session's match ID>", "set": 1, "winner": "<the winner's user ID>"}
```

The answer is `{accepted, settled, status, match_id}`, with, once the set is settled, the caller's `rating`, `level`, `level_text` and the game's `label`, the opponent's `opponent_rating`, `opponent_level` and `opponent_level_text` (see [Levels](#levels)), and `result`: what the set changed for the caller, `{won, label, rating_before, rating, level_before, level_before_text, level, level_text, change, change_text}`, the fields of the `ikemen_ranked_settled` notification. A claim sent again after the set was settled gets the caller's rating and level as they are now, without the opponent's, and the same `result`, which the set's record keeps (with the label its levels had, should the level settings change later); a claim sent again after the set was disputed gets its `reason`. So a game whose first answer was `open`, or that had no answer, learns the set's result from a claim it sends again, without the notification. A set settled before the server kept results has no `result`. The server accepts a claim only for a set it recorded, from one of the set's two players, while the set is open, and refuses the others with these Nakama error codes:

| Code | Refused |
|---|---|
| 3 `INVALID_ARGUMENT` | A field is missing or does not fit the set: no `match_id`, or a `winner` who is not one of the set's players. |
| 5 `NOT_FOUND` | The server made no ranked session with this ID, or has no record of the set: the session has no such set, or the server could not record it. |
| 7 `PERMISSION_DENIED` | The caller was not one of the set's players. |
| 9 `FAILED_PRECONDITION` | The match is an unranked session or a lobby, the set is settled, disputed or void, or the caller has already claimed the other winner. |
| 10 `ABORTED` | The set's record kept changing meanwhile; the claim can be sent again. |
| 16 `UNAUTHENTICATED` | No player's session. |

A claim sent again with the same winner is answered as the first was. When both claims name the same winner, the set settles: one storage transaction writes a settlement marker (`ikemen_settlement/<set ID>`, only if it does not exist yet), both players' new Elo ratings and the set's record, so claims sent at the same time, or a claim and a moderator's settlement at the same time, change the ratings once. Then the server writes both players' entries on the game's leaderboard and sends each player a notification with their level before and after the set (see [Levels](#levels)); neither can undo the settlement, and their failures are logged. When the claims differ, the set is disputed, and both players are told so. The second claim is due within `IKEMEN_RANKED_CLAIM_MINUTES` (15 by default) of the set's end; the server checks this when it next reads the set (for a claim or for the moderators' list), and a set whose session never reported its end (the server stopped meanwhile) times out 24 hours after it was created.

The ratings are Elo ratings per game (`ikemen_rating/<game>`, one record per player): 1000 to start with, a K-factor of 32 and a scale of 400, unless the server's ranking settings say otherwise (see [Ranking settings](#ranking-settings); the matchmaker reads the ratings with the same settings). By default they are classic Elo: the winner of a set gains K × (1 − the winner's expected score), 16 between equal players and more the stronger the loser was (up to 32), and the loser loses the same amount. For example 1000 beating 1600: +31.0 and −31.0; 1200 beating 1000: +7.7 and −7.7. The points on the ladder stay the same. A server can run Glicko-2 instead, where each player also has a rating deviation (see [Glicko-2](#glicko-2)), and can make repeat sets against one opponent count less (see [Repeat opponents](#repeat-opponents)).

**The upset rule.** A server's runner can turn it on with `IKEMEN_RANKING`, the preset `elo_upset_rule` (see [Ranking settings](#ranking-settings)), for every game or for some. The winner still gains the Elo amount. But the loser of an **upset** (the winner was rated lower before the set) loses only the regular amount, what a loss between equal players costs (K / 2 = 16), when the Elo amount is larger. Sets the favourite wins are plain Elo. For example 1000 beating 1600: +31.0 for the winner, −16 for the loser (classic Elo: −31.0); 1000 beating 1100: +20.5, −16; 1200 beating 1000: +7.7, −7.7. So beating a much stronger player earns a lot, and a strong player who meets an open searcher risks no more than any loss. What the rule does to the ratings over time: every upset creates K × (½ − the winner's expected score) points (up to 16) that no one loses. When players win as often as their ratings predict, the underdog of a pairing breaks even on average, while the favourite gains 1.6 to 2 points a set at 100 to 250 apart (1.2 at 400, 0.5 at 600). So ratings, and above all the top of the ladder, slowly rise. Two players who take turns winning (each win then an upset) both gain, about 0.7 points a set together; moderators who see such a pair can void their sets. Turning the rule off again keeps the ratings as they are: it only changes the sets settled after the next start.

The levels, titles and notifications follow from the new ratings. `games`, `wins` and `losses` count sets. Each set also updates both players' accomplishment stats: streaks, peak, upsets and opponents (see [Accomplishment stats](#accomplishment-stats)). The matchmaker pairs ranked players by the rating stored on the server, not by the one the client sends. Players see a level computed from their rating, which each server sets (see [Levels](#levels)).

The first version's fields still work: `result` (1: the caller won, 0: the caller lost) in place of `winner`, `opponent_id` and `game` (checked against the set when given) and `replay_hash` (claims whose hashes differ disagree).

Two players who agree on a false result are believed: agreeing claims prove only that both games, or both players, say the same.

### Claims sent again

An answer is final when it says what became of the set: `settled`, `disputed`, or a refusal (codes 3, 5, 7 and 9). A code 9 for a set that is no longer open (`ranked set <set ID> is <status>: it takes no more claims`, the answer to a claim that did not count) means its status: `void`, `disputed` or `settled`, without the set's result; the game then shows the line of that status (for a settled set, that it is settled), unless the server's notification brought the result. `open` is not final (the other player's claim has not come), and neither is a claim the server did not answer: no connection, the server stopped, or codes 10, 13, 14 and 16. A claim without a final answer is kept by the game (`src/nakama_ranked_queue.go`), in memory and in `save/ranked_pending.json`, and sent again: 5 seconds after the first send, 15 seconds after the second, then every 60 seconds; at once whenever the game connects to the server again (`nakama.connect`); and when the game next starts. It is sent until its answer is final, or until it is a day old; once the server's claim window (`IKEMEN_RANKED_CLAIM_MINUTES`) has passed, the server's answer is final (the set is disputed or void by then). A claim is sent only as the account that played the set: after a restart, the game signs in to the set's server with the account's device ID on its own, over the server's HTTP API, without the realtime connection (the player is not shown online).

The file:

```json
{"version": 1, "claims": [{"set_id": "<set ID>", "match_id": "<the session's match ID>", "set": 1,
  "winner": "<the winner's user ID>", "user_id": "<the claiming player's user ID>",
  "server": {"host": "127.0.0.1", "port": 7350, "server_key": "defaultkey", "device_id": "..."},
  "created": 1792112236, "sends": 3}]}
```

`created` is the time of the first send (Unix seconds) and `sends` the number of sends so far. `"ssl": true` is there only for a server reached over TLS, and `device_id` only when the account's device ID came from the server profile (`device_id`), not from `save/nakama_device_id`. The file is removed when no claim waits. A file that cannot be read is ignored, and replaced at the next change.

### Replays kept for moderators

In a ranked session both players' games publish their replay stream (see [Replay streaming](#replay-streaming)), and the session keeps both streams instead of relaying them: for each player, every stream the player's game published during the set, with their headers, inputs and ends. The session stores a player's replay of a set (`ikemen_ranked_replays/<set ID>:<user ID>`) when the set has been decided and the player's last stream of it has ended, when the player leaves the session, and when the session ends. The set's record lists each stored replay with its size and whether it is complete: the set was decided, every stream ended, the player did not leave before the set was decided, and nothing was left out for the size limit. The two players' replays of a set hold the same inputs; the second one is there for a set whose first replay is incomplete.

The session drops a stream message larger than its limit (a header or an end over 32 KB, a chunk over 8 KB). It keeps a stream only as it continues: each chunk must hold the frames that follow the ones kept (at most 30, each with its inputs), and the end must put the stream's end where those frames end; otherwise the stream ends where it was. It keeps at most `IKEMEN_RANKED_REPLAY_MAX_BYTES` per player and set (16 MiB by default, about 50 minutes of play), and no faster than play makes them: over all the session's sets, at most 256 KiB of a player's streams plus 16 KiB for each second the session has lasted (play publishes about 5.3 KB a second, and about 9 KB more per match). Past either limit, the stream ends at its last frames kept, the rest of the player's replay of the set is left out, and the replay is incomplete. A replay is kept for `IKEMEN_RANKED_REPLAY_DAYS` days (30 by default). Expired replays are removed lazily: up to 20 whenever a replay is stored or the moderators' list is read, and an expired replay that a moderator asks for. The set's record stays.

### Ranked settings

The ranked settings are Nakama runtime environment values (`runtime.env` in Nakama's configuration, or `--runtime.env NAME=value` on its command line). Fractions are allowed. The first three have upper limits, so that a server cannot be set to keep players' replays for years or fill its disk: at most 1440 claim minutes (a day), 365 replay days and 67108864 replay bytes (64 MiB). The modules hold a larger value at its limit and a negative one at 0, and IKEMEN Server Host refuses game settings over them.

| Setting | Default | Meaning |
|---|---|---|
| `IKEMEN_RANKED_CLAIM_MINUTES` | 15 | Minutes after the set's end within which the second claim must come; later, the set is disputed (or void when nobody claimed). |
| `IKEMEN_RANKED_REPLAY_DAYS` | 30 | Days a replay is kept. 0 keeps none: the sessions do not keep the streams. |
| `IKEMEN_RANKED_REPLAYS_PUBLIC` | `on` | `off` keeps the kept replays for the moderators; `on` lets players list and download the replays of settled sets (see [Ranked replays for players](#ranked-replays-for-players)). |
| `IKEMEN_RANKED_REPLAY_MAX_BYTES` | 16777216 | The most bytes of stream messages kept per player and set. |
| `IKEMEN_RANKED_NEW_OPPONENT_SETS` | 0 (off) | With a number n, a win over a player who has played fewer than n ranked sets gains only (their sets ÷ n) of the usual rating and points; the loser's loss counts in full. It makes farming rating off new throwaway accounts slower. Leave it off on a new server, where everyone starts with no sets; 3 is a fair value once a ladder has been running a while. |
| `IKEMEN_RANKED_RULES` | The built-in rules | The rules of ranked sets and their matches (see [Ranked rules](#ranked-rules)). |
| `IKEMEN_RANKING` | Classic Elo | How a ranked set changes the ratings, the levels players see and their titles (see [Ranking settings](#ranking-settings)). |
| `IKEMEN_RANKING_UNLISTED` | Empty | User ids (separated by commas, spaces or new lines) that never appear on any game's leaderboard (RANKINGS): test or staff accounts. They still play ranked and keep their ratings. An entry such an account already had goes the next time anyone opens RANKINGS. Remove an id to list the account again after its next set. |

### Ranked rules

Only the server's creator sets the rules of ranked play; players cannot. A player's own options (rounds, time, life, the Netplay Settings of older games) never change a ranked set or its matches. The rules are `IKEMEN_RANKED_RULES` in Nakama's `runtime.env`: a JSON object with `default`, the rules of every game, and `games`, entries by game ID (as a server profile names it) that take what they leave out from `default`.

```json
{"default": {"best_of": 3, "rounds": 2, "time": 99},
 "games": {"my_game": {"best_of": 5, "switch_sides": true, "life": 120}}}
```

| Field | Values | Built-in |
|---|---|---|
| `best_of` | Matches in a set: odd, 1–99 | 3 |
| `switch_sides` | The players change sides after each match | `false` |
| `winner_keeps_selection` | The winner of a match keeps their characters and team | `false` |
| `rounds` | Rounds to win a match (single, simul and tag), 1–10 | 2 |
| `time` | Round time, 10–999, or -1 for none | 99 |
| `life` | Life in percent, 10–300 | 100 |
| `game_speed` | -9 (slowest) to 9 (fastest), 0 normal; each step is 5 frames a second, whatever a game's own `GameSpeedStep` | 0 |
| `max_draw_games` | Draw games a match allows, -1 (any) to 10 | 1 |
| `auto_guard`, `guard_break`, `dizzy`, `red_life` | The game options of those names | `false`, `false`, `false`, `true` |

A value out of its range is clamped, and an unknown field or a value of the wrong type is left out; the server logs both, and the rules in effect, when it starts. A value that is not JSON gives the built-in rules. A game whose own configuration changes these options (`GuardBreak = 1`, say) should give its ranked rules the same values. Nakama reads `runtime.env` when it starts, so changes take a restart. `Ikemen_GO -server` writes the value from its profile (see [Optional dedicated-server launcher](#optional-dedicated-server-launcher)). When the value is set, a tournament created without match rules or a best-of takes the ranked rules of its game as its defaults (see [Default rules](#default-rules)).

How they reach the games:

1. The matchmaker's `MatchmakerAdd` hook writes the game's rules into every ranked ticket as string properties (`ranked_best_of`, `ranked_switch_sides`, `ranked_winner_keeps_selection`, `ranked_rounds`, `ranked_time`, `ranked_life`, `ranked_game_speed`, `ranked_max_draw_games`, `ranked_auto_guard`, `ranked_guard_break`, `ranked_dizzy`, `ranked_red_life`, and `ranked_rules`, their version, `1`), over whatever the game sent. It takes the games' own `ranked_*` clauses out of the ticket's query, so an older game that asks for another set length still finds players. Unranked tickets get the default set fields, so the casual pool is not split by players' ranked options.
2. Both games read the rules from the first matched ticket (`rankedRulesFromProperties` in `src/netplay_rules.go`); the session's label (`ranked_rules`) and the set's record (`rules`) carry the match rules too.
3. The game that hosts the session sends the match rules in place of its own options in the settings it sends the other game (`synchronizeNetplayConfig`), and both play by them. The guest applies the host's settings as every version does; in a ranked session it does not start a session whose host does not apply the server's rules (a changed game), and says why. A script's rules (`setNetplayMatchRules`, the command line's `-rounds`, `-time` and `-draws`) are not used in a ranked session.

Ranked generations: a game that applies the server's rules sends `ranked_client = 2`, outside its query; the hook gives each ranked ticket `ranked_gen` (`2`, or `1` for an older game) and adds it to the query, so the two generations are not paired in ranked and the host of a ranked session always applies the rules. An older game still plays by the server's set length, side switching and winner-keeps-selection, which it reads from the tickets.

On an older server (no `ranked_rules` in the tickets), a game plays the set rules that the first ticket carries and the host's own match options, as before. The `Netplay.Ranked` keys of the configuration file are no longer used and are not in the Netplay Settings screen; they stay in the file, with their sync tags, because games compare the list of host settings when a session starts and would refuse older games without them. A screenpack that still lists their items shows them, without effect on ranked play.

### Storage

Every record of the ranked sets is system-owned, with read and write permission 0: players can neither read nor change them through Nakama's storage API, and the modules read only the system-owned records.

| Collection | Key | Holds |
|---|---|---|
| `ikemen_ranked_sets` | The set ID | The set's record. |
| `ikemen_ranked_set_index` | A 13-digit number that counts down with the time the set was recorded (in milliseconds), `:`, the set ID | The sets, newest first, for the moderators' list. |
| `ikemen_ranked_replays` | `<set ID>:<user ID>` | A player's replay of the set: the stream messages as they came, the size, whether it is complete, and when it expires. |
| `ikemen_ranked_replay_expiry` | The expiry time (Unix seconds, 12 digits), `:`, a hash of the replay's key | When each replay expires, oldest first. |
| `ikemen_settlement` | The set ID | The settlement marker: the set's players, game and winner. |
| `ikemen_rating` | The game | A player's rating: owned by the player, who can read it but not write it (written by the server). It holds `rating`, `wins`, `losses` and `games`, and the accomplishment stats (see [Accomplishment stats](#accomplishment-stats)): `streak`, `best_streak`, `peak`, `peak_rating`, `upset_wins`, `best_upset`, `opponents`, `first_set`, `last_set`, `earned` and `v` (2), under Glicko-2 `rd` and `vol` (the rating deviation and the volatility, see [Glicko-2](#glicko-2)), with ladder points `points` (see [Ladder points](#ladder-points)), and in a game with tiers the player's step (see [Tiers](#tiers)): `tier` (`"<tier key>:<division from 0>"`), `tier_cfg` (the tiers' fingerprint), `tier_hold` (the sets count until which a promotion is protected) and `tier_best` (the key of the best tier reached). The server keeps fields it does not know. |
| `ikemen_rating_pairs` | A hash of the game and the pair's two user IDs | Two players' sets against each other: `game`, `players`, `sets`, `window_start`, `window_sets` (sets within `repeat.window_hours`, 24 by default, of the window's start, see [Repeat opponents](#repeat-opponents)) and `last_at`. It is written in the settlement's storage transaction; its first set counts a new opponent for both players. |
| `ikemen_ranking_state` | The game | Where the game's leaderboard sweep is (`sweep_cursor`, `""` between rounds) and when the last round ended (`sweep_at`); only in a game with the conservative score or the leaderboard's time limits (see [The score and the leaderboard](#the-score-and-the-leaderboard)). |

### Moderator RPCs

`ikemen_moderation.lua` registers three RPCs for the server's operators. They are called server to server, with Nakama's runtime HTTP key (`runtime.http_key`), and refuse any call made with a player's session (code 7). Over HTTP, with the payload as the request body:

```text
curl "http://127.0.0.1:7350/v2/rpc/ikemen_ranked_list?http_key=<runtime.http_key>&unwrap" -d '{"status": "disputed"}'
```

With `unwrap`, the request body is the payload and the answer is the RPC's JSON answer; without it, Nakama expects the payload as a JSON string and returns `{"payload": "<the answer as a string>"}`. An error answers with an HTTP error status and `{"code", "message"}`: 3 `INVALID_ARGUMENT` (a field is wrong), 5 `NOT_FOUND` (no such set, or no replay kept), 7 `PERMISSION_DENIED` (a player's session), 9 `FAILED_PRECONDITION` (the set is settled or void already) or 10 `ABORTED` (the set kept changing; call again).

**`ikemen_ranked_list`** `{status, limit, cursor, match_id}` → `{sets, cursor}`

- `status`: `disputed` (the default), `open`, `settled`, `void` or `all`. `limit`: 1 to 100 sets (20 by default). `cursor`: the `cursor` of the previous answer, for the next page; it is `""` after the last page. A page can hold fewer than `limit` sets before the last page (one call reads at most 50 pages of the index).
- `match_id`, a set ID: the list holds that set alone (or nothing), whatever its status unless `status` is given.
- A set whose second claim is overdue is marked disputed (`claim_timeout`) or void when the list reads it (see [Claims and ratings](#claims-and-ratings)); its players are told of a dispute then (see [Levels](#levels)).
- Newest first. Each set: `match_id` (the set ID, which the other RPCs take), `session` (the session's match ID), `set` (its number in the session), `game`, `build`, `best_of`, `rules` (the match rules, left out for a set an older matchmaker recorded), `status`, `reason`, `players` (`[{user_id, username, rating, level, level_text, result}]`, in the matchmaker's order, with each player's current rating and level, their tier block in a game with tiers (see [Where players see them](#where-players-see-them); without apex tiers, which need the rank), and, once the set has settled, `result`: the player's result in the set as the record kept it, `{won, label, rating_before, rating, level_before, level_before_text, level, level_text, change, change_text}`, plus `titles_earned`, `tier`, `tier_key`, `tier_before`, `promoted`, `demoted`, `placed`, `weight`, `system`, `points_before` and `points` when they apply, see [Claims and ratings](#claims-and-ratings); under Glicko-2 also each player's `rd`), `label` (the name of the game's level), `pair` (the two players' `{sets, window_sets, window_start}`: their settled sets in the game, and those in the current repeat window, see [Repeat opponents](#repeat-opponents); left out before their first settled set), `claims` (`[{user_id, winner, at}]`), `left_early` (user IDs), `replays` (`[{user_id, bytes, complete}]`), `played`, `created`, `ended`, `decided` (when the status last changed), `winner`, `settled_by` and `note`. Times are Unix times in seconds; `ended`, `decided`, `winner` and `settled_by` are left out until they apply.

**`ikemen_ranked_replay`** `{match_id, user_id}` → `{file_name, replay, user_id, complete, matches, bytes}`

- `match_id`: the set ID. `user_id`: whose replay (optional): without it, the first complete replay in the players' order, or else the longest.
- `replay` is a match replay file (see [Match replays](#match-replays)) encoded in base64, which this game plays (see [Watching a ranked set's replay](#watching-a-ranked-sets-replay)); `file_name` names it as the game names its replays, for example `2026-10-13_00h30m48s KAI vs ElPeleador (ranked a05f6f6b, KAI).replay`. `user_id` and `complete` describe the replay, `matches` is the number of the set's matches it holds, and `bytes` the size of the file.

**`ikemen_ranked_settle`** `{match_id, winner, void, note}` → `{status, match_id, winner}`

- Either `winner`, the user ID of one of the set's players, which settles the set for that player with the same rating change, settlement marker, leaderboard entries and notifications as the players' claims, or `void: true`, which voids it without a rating change or a notification. `note` (optional, at most 500 characters) is kept on the record.
- `status` is `settled` or `void`. A set that is settled or void already is refused (code 9); an open or disputed set can be decided.

### Watching a ranked set's replay

A moderator saves the decoded `replay` in the game's `save/replays` folder under its `file_name`, and plays it from WATCH MODE > REPLAY, or with `Ikemen_GO -replay <file>` (see [Playing a match replay](#playing-a-match-replay)). The file plays the set's matches one after another, each with the players' characters, stage, rules and online names, and the players on the sides they played; each match's description in the file (its `players`, with their sides) tells which side each player played. The moderator's game should be the set's game and build (`game` and `build` on the record), with the set's characters and stage (found by their select.def entry or their definition file). Files that differ from the players' are listed before the replay plays: with them, a match may play differently from the set. With the same content, each match plays as it did in the players' games, so the moderator sees who won it.

For example, with `curl` and `jq`:

```text
curl -s "http://127.0.0.1:7350/v2/rpc/ikemen_ranked_replay?http_key=<key>&unwrap" -d '{"match_id": "<set ID>"}' > answer.json
jq -r .replay answer.json | base64 -d > "save/replays/$(jq -r .file_name answer.json)"
```

### Ranked replays for players

`ikemen_replays.lua` lets any signed-in player list a player's settled ranked sets and download the server's kept replay of one, to watch it as a moderator would (see [Watching a ranked set's replay](#watching-a-ranked-sets-replay)). A set that is open, disputed or void is never listed or served: a disputed set's replays are the moderators' evidence. `IKEMEN_RANKED_REPLAYS_PUBLIC` = `off` in `runtime.env` keeps the replays for the moderators only (both RPCs answer code 7); it is `on` by default.

The two RPCs are named `ikemen_tournament_*` although they are not about tournaments: a game's scripts can call only RPCs with that prefix (`nakama.rpc`, `src/nakama_script.go`), so games already released can use them with a screenpack mod and no new engine. Each is limited per player and minute (30 lists, 240 parts; code 8 past it).

**`ikemen_tournament_replay_sets`** `{user_id, game, cursor}` → `{sets, cursor, days}`

- `user_id`: the player (a user ID, for example from RANKINGS). `game` (optional): that game's sets only.
- `sets`, newest first: `[{match_id, set, game, best_of, created, ended, players, bytes}]`, `players` being `[{user_id, username, won}]` in the players' order and `bytes` the size of the replay `ikemen_tournament_replay_file` serves.
- One call reads at most 10 pages of 100 sets of the set index; `cursor` is `""` once the index has been read to its end, otherwise the cursor for the next call (a call can return no sets and a cursor). `days` is `IKEMEN_RANKED_REPLAY_DAYS`.

**`ikemen_tournament_replay_file`** `{match_id, part}` → `{file_name, part, parts, text, bytes, matches, complete}`

- The set's replay as a match replay file (the one `ikemen_ranked_replay` gives without `user_id`), in parts of at most 512 KiB: `text` is part `part` (1 by default) of `parts`; the game joins them in order into a file of `bytes` bytes named `file_name`.
- Code 5 for a set that is not settled or has no replay kept, or whose replay expired.

## Ranking settings

The server's runner sets how each game's ranked ratings work, without editing the modules. Players cannot change any of it. The settings are `IKEMEN_RANKING` in Nakama's `runtime.env`, read by `ikemen_ranking.lua`. An entry picks a base (a preset), tunes it, and names the levels, tiers and titles players see. Without settings, the server runs classic Elo, shows the plain ratings and gives no tiers, placement or titles.

The bases are classic Elo, Elo with the upset rule, Glicko-2 and ladder points. Glicko-2 is implemented from Mark E. Glickman's public description of it ("Example of the Glicko-2 system"); TrueSkill is not used.

The value is a JSON object: `default`, the entry of every game, and `games`, entries by game ID (as a server profile names it, 1 to 114 bytes).

```json
{"default": {"preset": "elo_upset_rule",
             "levels": {"label": "Power level", "start": 9001, "top": 1000000000},
             "titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}]},
 "games": {"my_other_game": {"preset": "classic_elo", "rating": {"k_factor": 24}}}}
```

In a Nakama settings file, the value goes in single quotes:

```yaml
runtime:
  env:
    - 'IKEMEN_RANKING={"default":{"preset":"elo_upset_rule"}}'
```

A single quote inside the value is written twice, as YAML requires. `Ikemen_GO -server` writes the value from its profile's `ranking` field (see [Optional dedicated-server launcher](#optional-dedicated-server-launcher)).

### Presets

| Preset | What it is |
|---|---|
| `classic_elo` | The default. Classic, symmetric Elo: start 1000, K 32, scale 400; the loser loses what the winner gains. Plain levels labelled `Rating`. No tiers, no placement, no titles. |
| `elo_upset_rule` | `classic_elo` with the upset rule (`rating.upset_loss` `"regular"`): the loser of an upset loses at most K / 2 (see [Claims and ratings](#claims-and-ratings)). |
| `glicko2` | Glicko-2 (see [Glicko-2](#glicko-2)): RD 350 for a new player, 30 to 350, volatility 0.06, tau 0.5, RD growing every 7 idle days. 5 hidden placement sets. The near window widened by RD, up to 600. Repeat sets against one opponent count less after 3 within 24 hours (see [Repeat opponents](#repeat-opponents)). |
| `ladder_points` | Ladder points (see [Ladder points](#ladder-points)): players are ranked by points, 20 a win and 10 a loss, plus up to 10 for beating a higher rating, never below 0. Levels are the points, labelled `LP`. The `metals_points` tiers, whose floors hold: a Gold player never drops below 300 LP. 3 placement sets, listed meanwhile. Repeat sets against one opponent count less after 3 within 24 hours. Matching uses a hidden classic Elo rating. |

### How settings combine

1. **Preset.** A game entry uses its own `preset`, else the default's, else `classic_elo`.
2. **Starting point.** A game entry without its own preset starts from the finished default. A game entry with its own preset skips `IKEMEN_RANKING`'s default and starts from that preset, with `GAME_CONFIG` and `IKEMEN_LEVELS` still under it (see the layers below).
3. **Fields.** `rating`, `points`, `levels`, `placement`, `leaderboard`, `matching` and `repeat` merge field by field. `titles` and `tiers` replace whole: `"titles": []` gives no titles, `"tiers": false` no tiers. `"points": false` gives no points; under the `ladder_points` preset it also drops what the preset gives only for points (`rank_by` `points`, the `LP` label and the `metals_points` tiers, unless the entry sets them itself), and the log names each one. To take a game off a `ladder_points` default without that warning, give it another preset, such as `{"preset": "classic_elo"}`. Other values replace.
4. **Levels.** `levels.start` and `levels.top` go together. With neither, levels are the plain ratings.

Two older settings sit under `IKEMEN_RANKING`: `GAME_CONFIG` in `ikemen_rating.lua` (the `rating` fields of a game) and in `ikemen_matchmaker.lua` (a game's matching windows, by their older names: `elo_range` for `matching.near_range`, `max_elo_range` for `matching.max_old_range`, `open_matching` for `matching.open`), both edited in the file, and `IKEMEN_LEVELS` (label, start, top and titles, see [Level settings](#level-settings)). The layers, lowest first:

| # | Layer |
|---|---|
| 1 | The preset. |
| 2 | `GAME_CONFIG` in `ikemen_rating.lua` and in `ikemen_matchmaker.lua`, for the game. |
| 3 | `IKEMEN_LEVELS`. Its label counts only when the game's entry (or its `default`) names one other than `Rating`, so a preset's own label (`LP`) and the `Score` label stay. |
| 4 | `IKEMEN_RANKING`'s `default`, skipped when the game's entry names its own preset. |
| 5 | `IKEMEN_RANKING`'s entry for the game. |

When `IKEMEN_RANKING` replaces an `IKEMEN_LEVELS` value with a different one, the log says so.

### Fields

Every field is optional.

| Field | Values | In `classic_elo` |
|---|---|---|
| `preset` | `classic_elo`, `elo_upset_rule`, `glicko2`, `ladder_points` | |
| `rating.system` | `elo` or `glicko2`. Either way `rating` is on the Elo scale that starts at `initial_rating`. | `elo` |
| `rating.initial_rating` | 0–10000: a new player's rating | 1000 |
| `rating.rating_scale` | 100–2000: the Elo scale | 400 |
| `rating.k_factor` | 1–200: the most one set can move a rating | 32 |
| `rating.upset_loss` | `elo`: the loser loses what the winner gains. `regular`: the loser of an upset loses at most K / 2. | `elo` |
| `rating.provisional_sets` | 0–100: a player's first sets, which use `provisional_k_factor` (0: none) | 0 |
| `rating.provisional_k_factor` | 1–200 | 48 |
| `rating.floor` | 0 to `initial_rating`: no loss takes a rating below it | none |
| `rating.max_change` | 1 or more: the most one set adds or takes | none |
| `rating.rd_initial` | 30–500: a new player's rating deviation (Glicko-2) | 350 |
| `rating.rd_min` | 10 to `rd_initial`: the lowest RD | 30 |
| `rating.rd_max` | `rd_initial` to 500: the highest RD, idle growth included | 350 |
| `rating.volatility` | 0.01–0.2: a new player's volatility (σ) | 0.06 |
| `rating.tau` | 0.2–1.2: how fast the volatility can change (τ) | 0.5 |
| `rating.rating_period_days` | 0–365: an idle player's RD grows once per this many days (0: never) | 7 |
| `points` | Ladder points, tracked next to the rating, or `false` for none (see [Ladder points](#ladder-points)). An empty object `{}` turns them on with the values below. | none |
| `points.start` | 0–1000000, whole: a new player's points | 0 |
| `points.win`, `points.loss` | 0–1000, whole: the points a set win gives and a set loss takes | 20, 10 |
| `points.upset_bonus_per_100` | 0–100: extra points for a win, per 100 rating points the winner was below the loser | 2 |
| `points.upset_bonus_max` | 0–1000, whole: the most extra points one win can give | 10 |
| `points.floor` | 0–1000, whole, at most `start`: no loss takes points below it | 0 |
| `rank_by` | `rating`; `conservative`: the rating less `conservative_factor` RDs (Glicko-2); or `points` (a `points` object). The score the leaderboard sorts by, and levels and tiers come from (see [The score and the leaderboard](#the-score-and-the-leaderboard)). | `rating` |
| `conservative_factor` | 0–3 | 2 |
| `leaderboard.active_days` | 1–3650: listed only while the latest ranked set settled within this many days | none |
| `leaderboard.max_rd` | 30–500: listed only while RD, idle growth included, is at most this (Glicko-2) | none |
| `leaderboard.sweep_minutes` | 5–1440: how often the leaderboard is checked for players who stopped being listed, or whose conservative score changed | 60 |
| `levels.label` | 1–32 characters, none of them a control character: the name of the number | `Rating` (`Score` with `rank_by` `conservative`, `LP` with `rank_by` `points`) |
| `levels.start`, `levels.top` | Both or neither: `start` at least 1, `top` more than `start` and at most 9000000000000000 | none (plain) |
| `levels.span` | 1–100000: the score distance from `start` to `top` | 1000 |
| `placement.sets` | 0–50: a new player's first ranked sets, before they get a tier, titles and a rank (see [Placement](#placement); 0: none) | 0 |
| `placement.label` | 1–32 characters: shown in place of the tier while placing (`Placement 1/5`) | `Placement` |
| `placement.hidden` | `true`: placing players get no leaderboard entry | `true` |
| `tiers` | Skill tiers with divisions, lowest first, or `false` for none (see [Tiers](#tiers)) | none |
| `titles` | Up to 32 titles, hardest first (see [Titles](#titles)) | `[]` |
| `show_tier_as_title` | `true`: a player who holds no title has their tier as their `title`, so older games, which show titles but not tiers, show tiers too | `false` |
| `upset_margin` | 0–2000: how far below the loser a winner must have been for the set to count in `upset_wins` | 100 |
| `matching.near_range` | 0–2000: a near search pairs players at most this far apart (see [Matching windows](#matching-windows)) | 200 |
| `matching.open` | `false`: open searches are near searches | `true` |
| `matching.max_old_range` | 0–100000: the widest window an older game (no scope) may ask for | 1000 |
| `matching.widen_by_rd` | `true`: the near window is the player's RD when that is wider (Glicko-2) | `false` |
| `matching.max_near_range` | `near_range` to 5000: the widest near window with `widen_by_rd` | 600 |
| `repeat.free_sets` | 0–20: sets against the same opponent within `window_hours` that count fully (0: no limit; see [Repeat opponents](#repeat-opponents)) | 0 |
| `repeat.window_hours` | 1–720 | 24 |
| `repeat.factor` | 0–1: each set over `free_sets` counts this many times the one before | 0.5 |
| `repeat.min_weight` | 0.01–1: the least a set counts | 0.1 |

The settings are checked, and never stop the server. A value that is not a JSON object is ignored: the built-in settings apply. An unknown field is left out, with a guess at the field meant. A value out of range, or of the wrong type, is left out, and the layer below decides it. So does a `titles` value that is not a list or has more than 32 titles, and a `tiers` object whose list cannot work (see [Tiers](#tiers)). An invalid title is left out alone, and so is a title whose `min_tier` names no tier of the game. A field of an entry put at the top of `IKEMEN_RANKING` is left out, and the log says to put it under `default`. Values that do not fit together fall back, with the reason in the log: `rank_by` `points` without a `points` object (ranked by rating); a `points.floor` above `points.start` (it becomes `start`); `rank_by` `conservative`, `leaderboard.max_rd` or `matching.widen_by_rd` without Glicko-2; `upset_loss` `regular` with Glicko-2 (it has no upset rule); `rd_min` above `rd_initial`, or `rd_max` below it (both become `rd_initial`); `max_near_range` below `near_range`; `leaderboard.max_rd` below `rd_min` (nobody could be listed; it becomes `rd_min`); a `floor` above `initial_rating`. The server logs each problem when it starts, with what it used instead, then one line per game:

```text
ikemen ranking: IKEMEN_RANKING: default.ratng: unknown field (did you mean rating?); left out
ikemen ranking: IKEMEN_RANKING: games["hdbz"].rating.k_factor: 500 is more than 200; using 32 (from the preset elo_upset_rule)
ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles (IKEMEN_RANKING is not set)
ikemen ranking: game "hdbz": Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)
```

`IKEMEN_RATING`, an earlier setting of the upset rule, is no longer read: the log warns when it is set.

### The formulas

For a winner W and a loser L, rated R_W and R_L before the set, who had played g_W and g_L sets:

```text
expected = 1 / (1 + 10 ^ ((R_L − R_W) / rating_scale))
K_i      = provisional_k_factor if g_i < provisional_sets, else k_factor
gain     = K_W × (1 − expected)
loss     = K_L × (1 − expected)
the upset rule (upset_loss "regular", R_W < R_L): loss = min(loss, K_L / 2)
max_change:  gain = min(gain, max_change);  loss = min(loss, max_change)
R_W' = R_W + gain
R_L' = R_L − loss, but not below floor (a rating already below the floor does not drop)
```

With the defaults this is classic Elo: equal players ±16; 1000 beating 1600, +31.02 and −31.02 (the upset rule: −16). A set against a repeat opponent that counts less (weight w below 1, see [Repeat opponents](#repeat-opponents)) uses w × K for both players (and w × K / 2 for the upset rule): equal players with w 0.5, ±8.

Glicko-2 is in [Glicko-2](#glicko-2).

Ladder points are in [Ladder points](#ladder-points).

Levels (see [The formula](#the-formula)) come from the score: the rating, with `rank_by` `conservative` the rating less `conservative_factor` RDs, or with `rank_by` `points` the points. The origin is `initial_rating`, or `points.start` for points:

```text
level = start × (top ÷ start) ^ ((score − origin) ÷ span)
plain levels: level = score − initial_rating + 1000, rounded; under rank_by points, the points
```

### Accomplishment stats

Every settled set updates both players' stats, whatever the settings. So titles added later already have the history behind them. They are kept in the rating record (see [Storage](#storage)):

| Stat | Meaning |
|---|---|
| `streak` | Wins in a row; losses in a row as a negative number. |
| `best_streak` | The longest win streak. |
| `peak`, `peak_rating` | The highest score (see [The score and the leaderboard](#the-score-and-the-leaderboard)) and the highest rating reached in sets that counted fully. |
| `upset_wins` | Sets won against a player rated at least `upset_margin` higher. |
| `best_upset` | The largest rating gap overcome in a set win. |
| `opponents` | Distinct opponents. The pair object (`ikemen_rating_pairs`) counts each pair once. |
| `first_set`, `last_set` | When the player's first and latest ranked sets settled (Unix seconds). |
| `earned` | The keys of the kept titles the player earned. |

Stats start with the first set settled by these modules: an older record has 0, and its score and rating then as its peaks.

A set against a repeat opponent that counted less (see [Repeat opponents](#repeat-opponents)) counts in `wins`, `losses` and `games`, but leaves the winner's `streak`, a win streak of the loser's, `upset_wins`, `best_upset` and the peaks as they were. A loss streak still grows.

### Titles

An entry's `titles` are accomplishments players hold while they meet the conditions. For example:

```json
"titles": [
  {"name": "God of Destruction", "top": 10, "min_wins": 100},
  {"name": "Giant Slayer", "min_best_upset": 300, "keep": true},
  {"name": "Veteran", "min_sets": 200, "min_opponents": 25, "keep": true},
  {"name": "Regular", "min_sets": 30, "max_idle_days": 14}
]
```

| Field | Meaning |
|---|---|
| `name` | The title as players see it: 1 to 32 characters, none of them a control character. Required. |
| `key` | `a-z`, `0-9` and `_`, 1 to 24 characters, one per title of the entry. By default the name in lower case, with each run of other characters turned into `_` ("God of Destruction": `god_of_destruction`). Kept titles are stored by key, so a renamed title stays earned. |
| `description` | Up to 96 characters, for a list of the game's titles. |
| `top` | Leaderboard rank `top` or better (1–1000). |
| `min_wins` | Ranked sets won. |
| `min_sets` | Ranked sets played. |
| `min_level` | The current level. |
| `min_peak_level` | The level of the player's peak score. |
| `min_streak` | The current win streak. |
| `min_best_streak` | The best win streak. |
| `min_upsets` | `upset_wins`. |
| `min_best_upset` | `best_upset`, in rating points. |
| `min_opponents` | Distinct opponents. |
| `min_win_rate` | Percent (0–100) of sets won. The title must also have `min_sets` of at least 1. |
| `max_idle_days` | The latest ranked set settled within this many days (1–3650). |
| `min_tier` | A tier's `key`: the player's tier now is that one or a higher one (see [Tiers](#tiers)). |
| `keep` | `true`: once the player meets the conditions (when a set settles, or when the game asks for their rating), the title is theirs for good. A kept title cannot use `top`, `min_level`, `min_streak`, `max_idle_days` or `min_tier`, which can stop holding. |
| `hidden` | `true`: left out of lists of the game's titles for players who do not hold it. |

- A title needs at least one condition. All its conditions must hold.
- A player holds every title whose conditions they meet, and every kept title they earned that is still in the list. A placing player holds none.
- The title shown (`title` in the answers) is the first title of the list the player holds. So the list goes from the hardest title to the easiest.
- Titles are worked out each time an answer carries one. A player who drops to 11th loses a top-ten title at once. Changing the settings changes everyone's titles at the next answer.
- The rank is read only when a title of the game uses `top`, or the game has an apex tier.
- Nakama gives every leaderboard entry a rank of its own, even when two players have the same rating: of two players tied for 10th, exactly one is 10th. A top-ten player with too few wins leaves the place empty: it does not pass to the 11th.

### Tiers

Tiers are skill classes: Bronze, Silver, Gold, and so on, each with up to 5 divisions (Gold III, Gold II, Gold I). A player's tier follows their rating, but with a buffer, so a player near a boundary does not flip back and forth.

```json
"tiers": {
  "preset": "metals",
  "list": [
    {"key": "bronze", "name": "Bronze"},
    {"key": "silver", "name": "Silver", "min": 1000},
    {"key": "gold", "name": "Gold", "min": 1100, "announce": "Welcome to {tier}!"},
    {"key": "platinum", "name": "Platinum", "min": 1200},
    {"key": "diamond", "name": "Diamond", "min": 1325},
    {"key": "master", "name": "Master", "min": 1475},
    {"key": "legend", "name": "Legend", "min": 1475, "top": 10}
  ]
}
```

| Field | Meaning |
|---|---|
| `preset` | `metals`: the fields below as in the example without Legend, with 3 divisions, a buffer of 25 and 2 protected sets. `metals_points`, for a game ranked by points: Bronze; Silver 100; Gold 300; Platinum 600; Diamond 1000, with 3 divisions, no buffer, no protected sets and `tier_floor` on. The object's own fields replace the preset's. |
| `by` | What `min` is compared with: `score` (the default: what the leaderboard sorts by, the rating or the points), `rating`, or `level`: `min` is a level as players see it (`9001`). |
| `list` | 1 to 32 tiers, lowest first. The first has no `min`: it is the floor. Each later tier needs a `min`, at least the one before it, and more than the `min` of the last tier without `top`. |
| `list[].key` | `a-z`, `0-9` and `_`, 1 to 24 characters, one per tier. Screenpacks key their icons on it, and titles name it (`min_tier`). |
| `list[].name` | 1 to 32 characters, none of them a control character. |
| `list[].divisions` | 1–5: this tier's divisions, in place of the shared `divisions`. The first tier and the highest tier without `top` always have one. |
| `list[].top` | 1–1000: an **apex tier**. The player must also be ranked `top` or better on the leaderboard. It has one division, and it is worked out when an answer is made, never stored. Apex tiers come last, after every tier without `top`, each with the `min` of the tier it sits on or a higher one. A tier without `top` after an apex tier leaves out the tiers. |
| `list[].min_sets` | Ranked sets needed for this tier. A player with fewer stays in the step below it. |
| `list[].announce` | Up to 64 characters, `{tier}` for the tier's name: sent as `tier_announce` when a player is promoted (or placed) into this tier. |
| `divisions` | 1–5 (1): the divisions of each tier. |
| `division_names` | Up to 5 names, lowest first. A tier with fewer divisions uses the last ones. Without it: II, I; III, II, I; IV to I; V to I. |
| `name_format` | `{tier} {division}` by default: how a division's name is made. It must contain `{tier}`. A tier of one division shows its name alone. |
| `demotion_buffer` | How far below a step's floor a player may fall before they drop (in the unit of `by`; with `by` `level`, in rating points). 0 by default. |
| `promotion_protect_sets` | 0–20: after a promotion, this many sets cannot demote the player. |
| `tier_floor` | `true`: once a player reaches a tier, they never drop below its lowest division. In a game ranked by points (tiers by `score` or `level`), their points never drop below that tier's `min` either. The best tier reached is kept when the tiers change, while its `key` is still in the list. |

How a player's tier moves:

- The tiers without `top`, with their divisions, make steps. A tier from `min` a to the next tier's b with 3 divisions has steps at a, a + (b − a)/3 and a + 2(b − a)/3.
- After each set, a player moves up to the highest step their rating has reached (and whose tier's `min_sets` they have played), and the next `promotion_protect_sets` sets cannot move them down.
- Otherwise they stay while their rating is within `demotion_buffer` of their step's floor. Below that, they drop to the highest step whose floor, less the buffer, they are above.
- A player without a step yet (a new player, or tiers that changed) gets the step their rating reaches (with `tier_floor`, not below their best tier). With `metals`, a new player (1000) is Silver III, and a first loss (984) keeps them there.
- An apex tier shows in place of the player's step while they are ranked `top` or better and above its `min`.

The record keeps the step (see [Storage](#storage)). Changing the tiers gives everyone the step their rating reaches, at their next answer.

The answers carry a player's tier as a block (see [Where players see them](#where-players-see-them)): `tier` (`Gold II`), `tier_key`, `tier_index` (the tier's place in the list, from 1), `division` (1 for the lowest, 0 in a tier of one division), `tier_progress` (0–99: how far the rating is from this step to the next), `tier_at_risk` (`true` when the rating is in the buffer, below the step's floor), and `next_tier`, `next_tier_level_text` and `next_tier_value` (the next step's name, the level it starts at, and its floor).

### Placement

With `placement.sets`, a new player is *placing* until they have played that many ranked sets. Meanwhile they have no tier and no title, `ikemen_get_rating` has no `rank`, and with `placement.hidden` (the default) they get no leaderboard entry. With `placement.hidden` `false` they are listed after every placed player (their entry's score is 0), so they take no rank from placed players, and `top` titles and apex tiers count only placed players. The answers carry `placement`: `{label, played, needed}`. The set that ends placement places the player in the tier their rating reaches (`placed` in its result). Ratings change from the first set as usual.

### Glicko-2

With `rating.system` `glicko2` (the `glicko2` preset), each player has a rating, a rating deviation (RD: how sure the server is of the rating) and a volatility (σ: how much the player's results vary). A new player has RD 350, so their first sets move them fast; RD shrinks as they play, and grows again while they are idle. The rating stays on the Elo scale that starts at `initial_rating`, so levels, tiers, matching and older readers see the same kind of number. The record keeps RD and σ as `rd` and `vol` (see [Storage](#storage)).

Each ranked set is one rating period for both players (Glickman's steps 1 to 8, with one game), and both are updated from their values before the set:

```text
c   = rating_scale / ln 10                          (173.7178 at 400)
n   = whole rating periods since the player's last set (rating_period_days; 0: no growth)
mu  = (rating − initial_rating) / c
phi = min(√((RD / c)² + n × σ²), rd_max / c)         (the opponent's likewise: mu_j, phi_j)
g   = 1 / √(1 + 3 phi_j² / π²)
E   = 1 / (1 + exp(−g (mu − mu_j)))
v   = 1 / (w × g² × E × (1 − E))                    (w: the set's repeat weight, 1 unless it counts less)
Δ   = v × w × g × (s − E)                           (s: 1 for the winner, 0 for the loser)
σ'  : Glickman's step 5, the Illinois iteration, to 0.000001, at most 100 steps
phi* = √(phi² + σ'²);   phi' = 1 / √(1 / phi*² + 1 / v);   mu' = mu + phi'² × w × g × (s − E)
rating' = initial_rating + c × mu';   RD' = c × phi' (rd_min to rd_max);   then max_change and floor
```

The new rating, RD and σ are stored rounded to 0.000001, and the volatility step always stops within 100 steps, so every server works a set out the same way. Two new players' first set: 1162.31 and 837.69, RD 290.32 each. 1000 (RD 80) beating 1200 (RD 80): 1026.36 and 1173.64, RD 79.20 each. Four idle periods take RD 80 to 82.67. The answers carry RD rounded to 0.01 (`rd`, with idle growth in `ikemen_get_rating`).

### Ladder points

With a `points` object (the `ladder_points` preset), each player also has points: whole numbers, kept in their rating record next to the rating. With `rank_by` `points`, the leaderboard sorts by points, and levels and tiers come from them (plain levels are the points: `LP 325`). The rating still changes by Elo (or Glicko-2, when `rating.system` says so) and stays hidden: the matchmaker uses it, so losing points on purpose buys no easier opponents. For a winner W and a loser L, rated R_W and R_L and with points P_W and P_L before the set:

```text
bonus  = min(upset_bonus_max, floor(upset_bonus_per_100 × max(0, R_L − R_W) ÷ 100))
P_W'   = P_W + round(w × (win + bonus))
floor  = max(points.floor, with tier_floor: the min of the best tier L reached)
P_L'   = max(floor, P_L − round(w × loss)), but points already below the floor do not drop
```

w is the set's repeat weight (1 unless it counts less, see [Repeat opponents](#repeat-opponents)). round is to the nearest whole number, halves away from zero. With the `ladder_points` preset: a first set gives 20 and 0 (the floor); 900 beating 1300 gives the winner 20 + 8; a Gold player (300 or more) who loses at 305 has 300, and stays there through more losses. The answers carry `points` (and `points_before` and `points` in a set's result). A game can track points without ranking by them (`"points": {}` without `rank_by`): the answers carry them, and everything else stays the rating's.

### Repeat opponents

Win trading with a friend, or farming one weak player, is limited by `repeat`: after `free_sets` sets against the same opponent within a window of `window_hours`, each further set counts less. The window starts at the pair's first set after the previous window ended. The pair object (see [Storage](#storage)) counts the sets.

```text
n = the pair's sets in the window, this one included
w = 1                                          when free_sets is 0 or n ≤ free_sets
w = max(min_weight, factor ^ (n − free_sets))   otherwise
```

With `free_sets` 3 and `factor` 0.5 (the `glicko2` preset): sets 1 to 3 count fully, the 4th half, the 5th a quarter, then 0.125, then 0.1 for every later set, until the window ends. It is off in `classic_elo` and `elo_upset_rule`. A set that counts less still settles as usual. Its answers say so: `weight` in the notification, in the claim's `result`, in the set's record and in the moderators' list, which also shows each pair's counts (`pair`). IKEMEN GO shows "Repeat opponent: smaller change" on the screen after the set.

### The score and the leaderboard

The score is what the leaderboard sorts by and what levels and tiers by `score` come from: the rating, with `rank_by` `conservative` (Glicko-2) the rating less `conservative_factor` RDs, with idle growth, or with `rank_by` `points` the points (see [Ladder points](#ladder-points)). A new player's conservative score is 1000 − 2 × 350 = 300, so players climb as the server grows sure of them, and idle players sink. The matchmaker always uses the rating. Under `conservative`, the levels' label is `Score` unless the settings name one.

A player is listed on the leaderboard while all of these hold:

- they have played a ranked set, and are not placing under hidden placement;
- `leaderboard.active_days` is not set, or their latest ranked set settled within that many days;
- `leaderboard.max_rd` is not set, or their RD, idle growth included, is at most that.

The conservative score and these time limits change with time alone. So in such a game the server sweeps the leaderboard now and then: when `ikemen_leaderboard` (its first page) or `ikemen_get_rating` is called, and `leaderboard.sweep_minutes` have passed since the last sweep ended, it checks up to 200 entries a call, from where the last call stopped. An entry outside the time limits is removed, and one whose score changed is written again. `ikemen_get_rating` also removes the caller's own entry when they are outside the limits. A player who comes back is listed again by their next set. The game's `ikemen_ranking_state` object keeps where the sweep is, and a call claims each batch with a versioned write, so two calls never sweep the same entries. Classic games never sweep.

### Matching windows

`matching` sets the ranked search windows (see [Ranked matching scope](#ranked-matching-scope)): `near_range` for near searches; `open` `false` to turn open searches into near ones; `max_old_range` for older games, which send their own window; and, under Glicko-2, `widen_by_rd`, which widens a player's near window to their RD, up to `max_near_range`. The window stays mutual: two players meet only when each one's rating is inside the other's window.

### Examples

**Nothing set** is the same as `{"default":{"preset":"classic_elo"}}`.

**HDBZ** (Power level 9,001 for a new player, into the billions, the upset rule, and "God of Destruction" for the top ten with 100 or more ranked set wins):

```json
{"default": {"preset": "elo_upset_rule",
  "levels": {"label": "Power level", "start": 9001, "top": 1000000000},
  "titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}]}}
```

1000 beating 1600 gives +31.02 and −16. A new player is at Power level 9,001; 1016 is 10,840 and 984 is 7,474. The same setup in the older form, `IKEMEN_LEVELS` with the levels and titles plus `IKEMEN_RANKING={"default":{"preset":"elo_upset_rule"}}`, gives the same numbers and titles.

**A tuned Elo with accomplishment titles:**

```json
{"default": {"preset": "classic_elo",
  "rating": {"k_factor": 24, "provisional_sets": 10, "provisional_k_factor": 48, "floor": 700, "max_change": 40},
  "titles": [{"name": "Champion", "top": 1},
             {"name": "Unstoppable", "min_best_streak": 10, "keep": true},
             {"name": "Giant Slayer", "min_best_upset": 300, "keep": true},
             {"name": "Veteran", "min_sets": 200, "min_opponents": 25, "keep": true},
             {"name": "Regular", "min_sets": 30, "max_idle_days": 14}]}}
```

**Metal tiers with placement**, a Legend tier for the top 10, and a title for Gold players. Older games show the tier as the title of players who hold none:

```json
{"default": {"preset": "classic_elo",
  "tiers": {"preset": "metals", "list": [
    {"key": "bronze", "name": "Bronze"}, {"key": "silver", "name": "Silver", "min": 1000},
    {"key": "gold", "name": "Gold", "min": 1100}, {"key": "platinum", "name": "Platinum", "min": 1200},
    {"key": "diamond", "name": "Diamond", "min": 1325}, {"key": "master", "name": "Master", "min": 1475},
    {"key": "legend", "name": "Legend", "min": 1475, "top": 10, "announce": "You are a Legend!"}]},
  "placement": {"sets": 3},
  "show_tier_as_title": true,
  "titles": [{"name": "Champion", "top": 1}, {"name": "Golden", "min_tier": "gold"}]}}
```

```text
ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; tiers by score: Bronze, Silver 1,000, Gold 1,100, Platinum 1,200, Diamond 1,325, Master 1,475, Legend 1,475 (top 10); 3 divisions, demotion buffer 25, 2 sets kept after a promotion; placement: 3 sets (not on the leaderboard meanwhile); titles: "Champion" (top 1), "Golden" (Gold or higher); the tier is the title of players with none
```

**Tiers by level**, for HDBZ's Power levels (an option; not what HDBZ runs): Saiyan from 9,001 (a new player), Super Saiyan from 1,000,000, and so on.

```json
"tiers": {"by": "level", "demotion_buffer": 25, "promotion_protect_sets": 2,
  "list": [{"key": "earthling", "name": "Earthling"},
           {"key": "saiyan", "name": "Saiyan", "min": 9001},
           {"key": "elite", "name": "Saiyan Elite", "min": 100000},
           {"key": "ssj", "name": "Super Saiyan", "min": 1000000, "announce": "You transformed into {tier}!"},
           {"key": "ssj2", "name": "Super Saiyan 2", "min": 10000000},
           {"key": "ssj3", "name": "Super Saiyan 3", "min": 100000000},
           {"key": "ssjg", "name": "Super Saiyan God", "min": 1000000000}]}
```

With HDBZ's levels these start at ratings 1000, 1207.2, 1405.4, 1603.6, 1801.8 and 2000. A tier by level starts at the rating from which the level shown is `min`. Under the upset rule, ratings drift up slowly, so more players reach fixed thresholds over time; apex tiers (`top`) do not drift.

**Glicko-2 with metal tiers and accomplishment titles.** New players play 5 hidden placement sets. Players whose RD goes over 150 (players who have not settled in, or who stopped playing for a long time) leave the leaderboard until their next set:

```json
{"default": {"preset": "glicko2",
  "tiers": {"preset": "metals"},
  "leaderboard": {"max_rd": 150},
  "titles": [{"name": "Champion", "top": 1},
             {"name": "Unstoppable", "min_best_streak": 10, "keep": true},
             {"name": "Veteran", "min_sets": 200, "min_opponents": 25, "keep": true}]}}
```

```text
ikemen ranking: default: Glicko-2 (start 1000, scale 400, RD 350 for a new player, 30 to 350, volatility 0.06, tau 0.5, RD grows every 7 idle days); levels: the ratings, labelled "Rating"; listed while RD is at most 150; matching: near 200, widened by RD up to 600, open on; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); tiers by score: Bronze, Silver 1,000, Gold 1,100, Platinum 1,200, Diamond 1,325, Master 1,475; 3 divisions, demotion buffer 25, 2 sets kept after a promotion; placement: 5 sets (not on the leaderboard meanwhile); titles: "Champion" (top 1), "Unstoppable" (a best streak of 10, kept), "Veteran" (200 sets and 25 opponents, kept)
```

**Glicko-2 ranked by the conservative score**, for a ladder that rewards playing often:

```json
{"default": {"preset": "glicko2", "rank_by": "conservative", "leaderboard": {"active_days": 30}}}
```

**Ladder points with tier floors:** the leaderboard sorts by points, levels are the points (`LP 325`), and matching uses the hidden Elo rating. Once a player reaches Gold, they never drop below 300 LP:

```json
{"default": {"preset": "ladder_points",
  "points": {"win": 25, "loss": 12},
  "titles": [{"name": "Ladder King", "top": 1},
             {"name": "Contender", "top": 50, "min_win_rate": 60, "min_sets": 30},
             {"name": "Iron Will", "min_sets": 500, "keep": true}]}}
```

```text
ikemen ranking: default: ladder points (start 0, a win +25, a loss -12, an upset bonus of 2 per 100 rating points up to 10, floor 0), ranked by points; matched by classic Elo (start 1000, K 32, scale 400); levels: the points, labelled "LP"; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); tiers by points: Bronze, Silver 100, Gold 300, Platinum 600, Diamond 1,000; 3 divisions, a tier reached is kept, and so are its points; placement: 3 sets (on the leaderboard); titles: "Ladder King" (top 1), "Contender" (top 50 and 30 sets and a 60% win rate), "Iron Will" (500 sets, kept)
```

**Different settings per game:**

```json
{"default": {"preset": "classic_elo"},
 "games": {"my_game": {"preset": "elo_upset_rule", "titles": [{"name": "Veteran", "min_sets": 200, "keep": true}]},
           "my_glicko_game": {"preset": "glicko2"},
           "event_game": {"preset": "ladder_points"}}}
```

### Checking settings

`Ikemen_GO -server-check-ranking <file>` checks settings before a restart, with the server modules' own validator. The file can be a server profile, a JSON file with an `IKEMEN_RANKING` value (or one entry, taken as the default), or a Nakama settings file (`.yml`) with `runtime.env` lines. It prints the lines Nakama would log, and exits with 1 when there are problems (2 when it cannot check). It uses the modules of the profile (`-server-config`, `save/server.json` by default), or `nakama/modules`, and their `GAME_CONFIG`. A profile is checked with the `IKEMEN_*` values of its own Nakama settings file (`nakama_config`), such as `IKEMEN_LEVELS`. If that file sets `IKEMEN_RANKING` too, the check uses the profile's and warns; Nakama's log has the settings in effect.

```text
Ikemen_GO -server-check-ranking ranking.yml
Ikemen_GO -server-check-ranking ranking.yml -server-modules /srv/mygame/modules
```

`-server-modules <dir>` checks with the modules in that folder in place of the profile's: the modules your server runs. A folder that does not exist is reported as such; a folder without `ikemen_ranking.lua` has modules older than the ranking settings.

`Ikemen_GO -server-describe-ranking [modules folder]` prints, as JSON, every field of an entry with its type, range, label, help and the system it is for (`only`: `elo`, `glicko2` or `points`), the presets with their values and names, the title conditions, the tier presets and the limits. The control windows build their Ranking forms from it, so their ranges are the modules' own. Without a folder it uses `-server-modules`, else the profile's modules.

### Previewing a change

`ikemen_ranking_preview` shows what a game's leaderboard would look like with other settings, before you restart with them. It needs the runtime HTTP key (see [Moderator RPCs](#moderator-rpcs)); a player's session gets code 7. It writes nothing.

```text
curl "http://127.0.0.1:7350/v2/rpc/ikemen_ranking_preview?http_key=<runtime.http_key>&unwrap" \
  -d '{"game": "my_game", "ranking": "{\"default\":{\"preset\":\"glicko2\",\"tiers\":{\"preset\":\"metals\"}}}"}'
```

**`ikemen_ranking_preview`** `{game, ranking}` → `{game, problems, summary, summary_before, warnings, before, after, tiers_before, tiers_after, placing_before, placing_after, listed_before, listed_after, scanned, more}`

- `ranking` is the proposed `IKEMEN_RANKING` value, as text or as an object. An object without `default` or `games` is one entry, the default, as in a `-server` profile. `""` means no `IKEMEN_RANKING`. The server's other `runtime.env` values (`IKEMEN_LEVELS`) stay as they are.
- `problems` and `summary` are the lines the server would log with the proposed value; `summary_before` has the lines of its own settings.
- `warnings` says what changes the meaning of the stored numbers: the rating system, `initial_rating`, `rating_scale`, ladder points turned on or off, or `points.start`. Stored ratings are never converted, so make such a change together with a reset of the game's ranked data (see [What changing settings does](#what-changing-settings-does)).
- `before` and `after` are the top 20 players now and with the proposed value: `{rank, user_id, name, score, level_text, tier, tier_key, title, wins, losses, games}`. Both come from the players' stored rating records, worked out with the current settings and the proposed ones, so players without a leaderboard entry (placing, or outside the time limits) count too. So `before` is the leaderboard as the current settings make it. Entries written under older settings can differ until they are written again: for example, entries kept from before hidden placement was turned on (see [What changing settings does](#what-changing-settings-does)).
- `tiers_before` and `tiers_after` count the players in each tier, by key; `placing_*` counts those placing and `listed_*` those listed.
- `scanned` is the number of the game's rating records read: at most 2000, the first ones in storage order. `more` is true when there were more.
- A missing `game`, a game id over 114 bytes or a missing `ranking` gets code 3.

The server kit's window (`server-kit/server-control.py`) has a **Ranking** row that does all this with a form: a preset, the levels, tiers, titles and the tuning fields from `-server-describe-ranking`, with Check, Preview and Advanced (JSON) buttons. It saves `ranking/<id>.yml` and gives it to the server ([server-kit/README.md](server-kit/README.md#ranking)).

### What changing settings does

- Nakama reads `runtime.env` when it starts, so a change takes a restart.
- Ratings are never worked out again from past sets. K, the upset rule, the provisional settings, the floor, `max_change`, τ, the repeat limit and the matching windows change only what happens after the restart.
- `rank_by`, `conservative_factor` and the leaderboard's time limits change the scores and who is listed: each entry is written again at the player's next set or `ikemen_get_rating`, or by the sweep. Until then the RANKINGS list can be mixed.
- Levels, labels and titles are worked out when an answer is made, so they change at once, for everyone. So are apex tiers. Other tiers are kept in each record: changed tiers give each player the step their rating reaches, at their next answer, without the buffer (with `tier_floor`, not below their best tier).
- Turning placement on does not hide players who already have entries. A player with fewer sets than `placement.sets` is placing again until they reach it. To hide such players at once, stop the server and delete only the game's leaderboard entries (the last line of the SQL below); each player who is not placing gets their entry back at their next set or `ikemen_get_rating`.
- `initial_rating` and `rating_scale` change what a stored rating means, and so does a change of system (from Elo to Glicko-2, or back). Turning ladder points on gives every player who has no points yet `points.start`, whatever they have played, and changing `points.start` moves no one. On a server with stored ratings, make these changes together with a reset of the game's ranked data. Stop the server, then in its database (`psql`, or `cockroach sql`), for the game `my_game`:

  ```sql
  DELETE FROM storage WHERE collection = 'ikemen_rating' AND key = 'my_game';
  DELETE FROM storage WHERE collection = 'ikemen_rating_pairs' AND value->>'game' = 'my_game';
  DELETE FROM storage WHERE collection = 'ikemen_ranking_state' AND key = 'my_game';
  DELETE FROM leaderboard_record WHERE leaderboard_id = 'ikemen_rating.my_game';
  ```

  Then start it. Every player starts again at the initial rating. The sets' records stay, for the moderators.
- Older modules (from before `ikemen_ranking.lua`) read only `rating`, `wins`, `losses` and `games`, and drop the stats at a player's next set. Back up the database before going back to them.
- Clients of every version keep working: the answers only gain fields.

## Levels

Each player keeps an ordinary Elo rating per game (see [Claims and ratings](#claims-and-ratings)): it starts at 1000, the matchmaker pairs ranked players by it, and each ranked set changes it, by 16 between two players of the same rating. What players see is a level computed from it, which each server's creator sets: for example, a community where every new player has a power level of 9,001 and the best players reach the billions. Without settings, the level is the Elo rating itself, labelled `Rating`, as servers showed before. The levels are part of the ranking settings (`levels` in `IKEMEN_RANKING`, see [Ranking settings](#ranking-settings)); `IKEMEN_LEVELS` below is the older way to set them, still read under `IKEMEN_RANKING`.

### The formula

```text
level = start × (top ÷ start) ^ ((Elo − 1000) ÷ 1000)
```

`start` is the level of a new player, whose rating is 1000 (with another `rating.initial_rating`, the formula measures from that one), and `top` the level of a player 1000 Elo above a new one (`levels.span` in `IKEMEN_RANKING` changes that distance), which in a large community is the very top. Each step of Elo multiplies the level by the same factor, so a level is always positive, however low the rating. Levels are rounded to whole numbers, at least 1 and at most 9,000,000,000,000,000: up to there, the server's numbers (64-bit floating point) hold every whole number exactly. The settings only map ratings to levels: changing them changes every player's level at once, and no stored rating.

With `start` 9001 and `top` 1,000,000,000:

| Elo | Level |
|---|---|
| 0 | 1 |
| 600 | 86 |
| 984 (a new player who lost a set to another) | 7,474 |
| 1000 (a new player) | 9,001 |
| 1016 (a new player who won a set against another) | 10,840 |
| 1100 | 28,765 |
| 1500 | 3,000,167 |
| 2000 | 1,000,000,000 |
| 2200 | 10,212,729,937 |

### Level settings

`IKEMEN_RANKING`'s `levels` set the levels (see [Ranking settings](#ranking-settings)). The older `IKEMEN_LEVELS`, a runtime environment value like the [ranked settings](#ranked-settings), still works: it is a layer under `IKEMEN_RANKING`, which wins where both set a value. Its value is a JSON object:

```json
{
  "default": {"start": 9001, "top": 1000000000, "label": "Power level"},
  "games": {
    "my_other_game": {"start": 100, "top": 10000, "label": "Rank"},
    "my_third_game": {"label": "Score"}
  }
}
```

| Field | Meaning |
|---|---|
| `default` | The levels of every game without an entry of its own. Without it, the plain Elo ratings, labelled `Rating`. |
| `games` | Entries of their own, by game ID: the `game` of the game's server profile (see [Shipped client server profiles](#shipped-client-server-profiles)), which the game sends in its tickets. A game ID has 1 to 114 bytes, so that the game's leaderboard ID (see [Leaderboards](#leaderboards)) fits in Nakama's 128. |
| `start`, `top` | Both, or neither. `start` is a number of at least 1, `top` a number more than `start` and at most 9000000000000000. A game's entry without them takes the default's. |
| `label` | The name of the number, as players see it before the level: 1 to 32 characters, none of them a control character (surrounding spaces are removed). A game's entry without one takes the default's, and the default's is `Rating`. |
| `titles` | Titles players hold while they rank high on the game's leaderboard (see [Titles in IKEMEN_LEVELS](#titles-in-ikemen_levels)): a list of up to 16 `{"name", "top", "min_wins"}` objects. A game's entry without titles takes the default's; `"titles": []` gives it none. |

Each field is optional, and any other field is an error. In Nakama's YAML configuration file, the value goes in single quotes:

```yaml
runtime:
  env:
    - 'IKEMEN_LEVELS={"default": {"start": 9001, "top": 1000000000, "label": "Power level"}}'
```

A single quote inside the value is written twice, as YAML requires: a label `Saiyan's power` is written `"label": "Saiyan''s power"`. A single quote written once ends the value early, and Nakama does not start (`Could not parse config file`).

The server reads the value when it starts, and logs the levels in effect:

```text
ikemen levels: levels are start 9001, top 1000000000, labelled "Power level"; game "my_other_game": start 100, top 10000, labelled "Rank"; game "my_third_game": start 9001, top 1000000000, labelled "Score"
```

A value that is not valid is logged as an error, with what is wrong, and the server shows the plain Elo ratings for every game:

```text
ikemen levels: IKEMEN_LEVELS is not valid (default: top must be more than start): levels are the plain Elo ratings, labelled "Rating", for every game
```

### Titles in IKEMEN_LEVELS

An `IKEMEN_LEVELS` entry's `titles` name titles for the best players, in the first form titles had: `{"name", "top", "min_wins"}`. A player holds one while their leaderboard rank is `top` or better **and** they have won at least `min_wins` ranked sets (`min_wins` 0 when left out; `top` a whole number from 1 to 1000, required here). These are the same titles as in `IKEMEN_RANKING` (see [Titles](#titles)), with the same meaning; `IKEMEN_RANKING`'s `titles`, when set, replace them.

```json
{"default": {"start": 9001, "top": 1000000000, "label": "Power level",
             "titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}]}}
```

Any other field of a title is an error here. Titles that are not valid only cost their entry its titles, not its levels: the server logs an error and starts with the levels and without those titles.

```text
ikemen levels: IKEMEN_LEVELS has titles that are not valid (default: titles[1]: top must be a whole number from 1 to 1000): that entry has no titles
```

The line about the settings names the titles in effect: `levels are start 9001, top 1000000000, labelled "Power level", titles "God of Destruction" (top 10, 100 wins)`.

### Where players see them

The server writes each level as text too (`level_text`), with thousands separators (`9,001`), so that every client shows the same text; levels reach billions and more, past what a 32-bit integer holds, and a client that reads them as numbers needs 64-bit ones. IKEMEN GO shows the player's level (and title) while it searches for a ranked match, and the set's result after each ranked set (see [The screen after a ranked set](#the-screen-after-a-ranked-set)). Each game's leaderboard lists the players by rating, with their levels and titles, for the game's RANKINGS screen (see [Rankings](#rankings)) and for a launcher to show (Nakama Matchmaker's does).

Every answer below that carries a player's level also carries `title`, the title the player holds (see [Titles](#titles)), on a server whose settings give the game titles; it is left out when the player holds none.

These answers carry the levels:

- **`ikemen_get_rating`** `{game}` → `{rating, games, wins, losses, level, level_text, label, title, system, rank_by, stats, titles_held, rank, tier block, placement}`: the caller's Elo `rating`, the ranked sets they played, won and lost, their `level` as a number and as text, and the `label` of the game's number. `system` is `elo` or `glicko2`, and `rank_by` `rating`, `conservative` or `points`. Under Glicko-2, `rd` is the caller's RD with idle growth, rounded to 0.01. With `rank_by` `conservative` or `points`, `score` is the caller's score (the level comes from it). In a game with ladder points, `points` is the caller's points. `stats` is `{streak, best_streak, peak_level, peak_level_text, upset_wins, best_upset, opponents, last_set}` (see [Accomplishment stats](#accomplishment-stats); `best_upset` rounded, `last_set` left out before the first set). `titles_held` lists every title the caller holds, in list order, on a server whose settings give the game titles. `rank` is the caller's leaderboard rank, when they have an entry and are not placing. In a game with tiers, the answer has the caller's tier block (`tier`, `tier_key`, `tier_index`, `division`, `tier_progress`, `tier_at_risk`, `next_tier`, `next_tier_level_text`, `next_tier_value`, see [Tiers](#tiers)), or `placement` (`{label, played, needed}`) while the caller is placing. A player without a rating has the rating new players start with. It stores the kept titles the caller meets and has not earned yet (titles added to the settings later). When the caller has played a ranked set and their leaderboard entry is missing or older than their rating (a rating from before the leaderboards, a write that failed, or the first version's metadata), it writes the entry. A payload without `game` is refused with code 3.
- The answer to a claim, once the set is settled, with the caller's level before and after the set (see [Claims and ratings](#claims-and-ratings)), and `title`, the caller's title now. The answer to the claim that settled the set also has, in its `result`, what the notification has beyond the kept result (see [Notifications](#notifications)): `title_before`, `title`, the tier block, `tier_before`, `promoted`, `demoted`, `placed`, `tier_announce`, `placement`, `streak`, `new_best_streak`, `new_peak` and `rd`, each when it applies, exactly as the notification has them. A `result` has `titles_earned` too when the set earned the caller kept titles, `weight` when the set counted less (see [Repeat opponents](#repeat-opponents)), and `system` (`glicko2`) under Glicko-2. The answer to a claim sent again has the result kept with the set: its `tier`, `tier_before`, `promoted`, `demoted` and `placed` are the stored steps, without apex tiers.
- The moderators' list of sets, with each player's current level (and tier, and RD under Glicko-2), and their levels before and after a settled set (see [Moderator RPCs](#moderator-rpcs)).
- **`ikemen_ranking_info`**, how ranking works in the game (see [How ranking works](#how-ranking-works)).

### Leaderboards

Each game has a leaderboard: the Nakama leaderboard `ikemen_rating.<game ID>`, created when the game's first ranked set settles. It is authoritative: only the server writes it, and Nakama refuses players' writes and deletes (code 7). A player's record has their score (the rating, the conservative score or the points, see [The score and the leaderboard](#the-score-and-the-leaderboard)) times 1000, rounded to a whole number (at least 0; 0 while they are placing), as its score and the sets they won as its subscore, highest score first, so that the order follows the levels, which come from the exact score; its metadata (`v` 2) holds the rating itself, `wins`, `losses`, `games`, the stats (`peak`, `streak`, `best_streak`, `upset_wins`, `best_upset`, `opponents`, `last_set`, and `earned` when the player has kept titles), under Glicko-2 `rd` and `vol`, with ladder points `points`, and the tier step (`tier`, `tier_cfg`), so the rows' levels, titles and tiers need no other read. A placing player gets no entry while placement is hidden (see [Placement](#placement)), nor does a player outside the leaderboard's time limits (see [The score and the leaderboard](#the-score-and-the-leaderboard)). When a set settles, the server writes both players' records. A player whose rating dates from before the leaderboards appears after their next set, or when their game next asks for their rating (`ikemen_get_rating`, which IKEMEN GO calls when the player queues for a ranked match); the same call rewrites an entry with the first version's metadata. Levels and titles are computed when the leaderboard is read.

**`ikemen_leaderboard`** `{game, limit, cursor}` → `{label, records, cursor, mine, tiers, placement, system, rank_by}`

Called with a player's session, or server to server with the runtime HTTP key, like the [moderator RPCs](#moderator-rpcs).

- `game`: the game ID. `limit`: 1 to 100 records (20 by default). `cursor`: the `cursor` of the previous answer, for the next page; it is `""` after the last page.
- `records`: `[{rank, user_id, name, level, level_text, wins, losses, title}]`, highest score first, `rank` counting from 1; `title` is left out for a player who holds none. `name` is the player's online name (see [Online names](#online-names)): the account's display name, or its username until the player chooses a name, at most 16 characters.
- `mine`: the caller's own record, with its rank, whichever page is asked for; left out when the caller has no record, or the call has no player's session.
- In a game with tiers: `tiers` is `true`, each record has `tier`, `tier_key`, `tier_index` and `division`, and `mine` has the whole tier block (see [Tiers](#tiers)). A record of a placing player (placement not hidden) has `placement` instead.
- `placement` (`{label, played, needed}`): the caller is placing.
- `system` and `rank_by`, in a Glicko-2 game or a game not ranked by its rating (the conservative score, ladder points). An Elo game ranked by its rating, with or without the upset rule, has neither.
- `label`: the name of the game's number. A game none of whose sets has settled has no records.
- Errors: code 3 `INVALID_ARGUMENT` for no `game`, a game ID over 114 bytes, or a `limit` out of range.

```text
curl "http://127.0.0.1:7350/v2/rpc/ikemen_leaderboard?http_key=<runtime.http_key>&unwrap" -d '{"game": "my_game", "limit": 2}'
```

```json
{"label": "Power level", "cursor": "<the next page's cursor>",
 "records": [{"rank": 1, "user_id": "<user ID>", "name": "KAI", "level": 12943, "level_text": "12,943", "wins": 2, "losses": 0},
             {"rank": 2, "user_id": "<user ID>", "name": "ElPeleador", "level": 9153, "level_text": "9,153", "wins": 1, "losses": 1}]}
```

### Notifications

When a set settles, by its players' claims or by a moderator, the server sends each of its two players a Nakama notification with their level before and after the set. When a set becomes disputed, it tells both players that a moderator will decide; that moderator's settlement then sends the settled notification. A void set sends nothing. The notifications are persistent: a player who was not connected finds them in Nakama's notification list (`GET /v2/notification`). IKEMEN GO receives them as the `notification` event (see [Lua API](#lua-api)).

| Subject | Code | Content |
|---|---|---|
| `ikemen_ranked_settled` | 4101 | `match_id` (the set ID), `session` (the session's match ID), `set` (its number in the session), `game`, `won` (whether this player won the set), `settled_by` (`players` or `moderator`), `label`, `rating_before`, `rating`, `level_before`, `level_before_text`, `level`, `level_text`, `change` (`level` − `level_before`), `change_text` (with its sign: `+1,839`, `-1,527`, `+0`), `wins` and `losses` (the player's sets, this one included), and on a server with titles `title_before` and `title`: the title the player held just before the set's leaderboard entries were written, and the one they hold after (each left out when none). A `title` that differs from `title_before` is newly earned; IKEMEN GO shows "New title: God of Destruction!". `titles_earned` (only when there are any): the names of the kept titles this set earned the player. In a game with tiers: the tier block after the set (see [Tiers](#tiers)), `tier_before`, and `promoted`, `demoted` or `placed` (`true`, when the tier went up, went down, or placement ended), with apex tiers worked out from the ranks before and after; `tier_announce`, the tier's `announce` text, on a promotion into a tier that has one. While the player is placing: `placement` (`{label, played, needed}`). `streak` (2 or more wins in a row, and `new_best_streak` when it is the player's best) and `new_peak` (a win that took the player above their peak), only when they apply. `weight` (below 1) when the set counted less (see [Repeat opponents](#repeat-opponents)); such a set has no `streak`, `new_best_streak` or `new_peak`. Under Glicko-2, `rd`: the player's RD after the set, rounded to 0.01. In a game with ladder points, `points_before` and `points`: the player's points before and after the set (the claim's `result` and the set's record have them too). |
| `ikemen_ranked_disputed` | 4102 | `match_id`, `session`, `set`, `game` and `reason`: `claims_disagree` or `replay_hash_disagree` (the claims disagree), or `claim_timeout` (the second claim did not come in time, which the server finds when it next reads the set, see [Claims and ratings](#claims-and-ratings)). |

For example, the winner of a first set between two new players, on a server with the settings above:

```json
{"match_id": "<set ID>", "session": "<set ID>", "set": 1, "game": "my_game", "won": true, "settled_by": "players",
 "label": "Power level", "rating_before": 1000, "rating": 1016, "level_before": 9001, "level_before_text": "9,001",
 "level": 10840, "level_text": "10,840", "change": 1839, "change_text": "+1,839", "wins": 1, "losses": 0}
```

The leaderboard entries and the notifications follow the settlement's storage transaction and cannot undo it: when one fails, the server logs the failure, and the settlement stands.

### How ranking works

**`ikemen_ranking_info`** `{game}` → `{system, system_name, rank_by, label, placement, levels, tiers, tier_floor, titles, matching, repeat, points}`: what players may know of the game's ranking settings, for a screen that explains them. Called with a player's session, or with the runtime HTTP key.

- `system` (`elo`, `glicko2`), `system_name` (`classic Elo`, `Elo with the upset rule`, `Glicko-2`, or `ladder points` for a game ranked by points), `rank_by` (`rating`, `conservative`, `points`) and `label`.
- `placement`: `{sets, label, hidden}`.
- `levels`: `start_text`, the level of a new player, and `top_text` with exponential levels.
- `tiers`: `[{key, name, index, divisions, min_value, min_level_text, top, min_sets}]`, lowest first; `divisions` lists the division names of a tier that has more than one; the floor tier has no `min_value`; `top` only on apex tiers. `tier_floor` is `true` when a tier reached is kept.
- `titles`: `[{key, name, text, keep}]`; `text` is the title's `description`, or its conditions in English (`Top 10 and 100 wins`). Hidden titles are left out unless the caller holds them.
- `matching`: `{near_range, open}`, the matchmaker's near window and whether open searches are allowed, and `max_near_range` when the window widens with RD.
- `repeat`: `{free_sets, window_hours}`, when repeat sets against one opponent count less.
- `points`: `{start, win, loss, upset_bonus_per_100, upset_bonus_max, floor}`, in a game with ladder points.
- K and the other numbers of the rating system are not in it. A missing `game`, or one over 114 bytes, is refused with code 3. An older server has no such RPC: games then hide the screen that shows it.

```json
{"system": "elo", "system_name": "Elo with the upset rule", "rank_by": "rating", "label": "Power level",
 "placement": {"sets": 0, "label": "Placement", "hidden": true},
 "levels": {"start_text": "9,001", "top_text": "1,000,000,000"},
 "tiers": [], "matching": {"near_range": 200, "open": true},
 "titles": [{"key": "god_of_destruction", "name": "God of Destruction", "text": "Top 10 and 100 wins"}]}
```

### Rankings

A title menu item named `onlinerankings` opens the RANKINGS screen: the game's leaderboard (`nakama.getLeaderboard`, the `game` of the server profile), ten players a page, best first, with each player's rank, online name, level, ranked sets won and title, and the player's own row under the list whichever page shows. Up and down (or left and right) turn the pages; the lobby search menu's confirm and cancel keys and Esc go back. The default title menu does not include it; a screenpack adds it, for example in its network submenu next to the ranked match:

```ini
menu.itemname.menunetwork.onlineranked = RANKED MATCH (ONLINE)
menu.itemname.menunetwork.onlinerankings = RANKINGS
```

In a game with tiers, each row also has the player's tier, under the level, and the screen shows the player's next tier and how far they are from it. A placing player sees `Placement 1/3` in place of their row. On a server with `ikemen_ranking_info` (see [How ranking works](#how-ranking-works)), the screen's info key (Start by default) opens HOW RANKING WORKS over the list: the rating system (for Glicko-2, or a game ranked by the conservative score), or for ladder points the points of a win and a loss and the most an upset adds, the repeat limit, placement, the tiers with the levels they start at (and "A TIER REACHED IS KEPT" with `tier_floor`), and the titles with their conditions; the page keys scroll it, and the same key, confirm or cancel close it.

The screen is drawn from `[Lobby Info]`'s `rankings.*` keys, with the lobby's fonts, fades, sounds and background (see [lobby-screenpack.md, Rankings](lobby-screenpack.md#rankings)).

## Online names

A player's online name is the account's display name (Nakama's `display_name`). Lobbies show it, and the fight screen shows it in place of the name of the character the player controls (see [Online names on the fight screen](#online-names-on-the-fight-screen)). Names need not be unique: the server and the scripts tell accounts apart by their user IDs, and lobbies show each member's tag beside the name, four digits taken from the account ID (for example `KAI (7841)`), so that members with the same name can be told apart. A tag identifies an account for other players; it does not prove it, since new accounts are cheap.

A name has 2 to 16 characters and no control characters; surrounding spaces are removed. Which characters a game accepts is up to its lifebar: the lobby screens accept a name only when the fight screen's name fonts can draw every character of it (`nakama.nameMissing`), in the name element of each team mode's layout, since the name stands in for a character's name there. A game whose lifebar font has capitals only therefore accepts names in capitals only. Lifebar and screenpack fonts are usually bitmap fonts, which draw printable ASCII only; [lobby-screenpack.md, Fonts](lobby-screenpack.md#fonts) describes what the lobby's fonts must cover.

The server's `ikemen_account_name` RPC (`nakama/modules/ikemen_account.lua`) checks the length and the control characters and stores the name as the account's display name. It fails with Nakama error code 3 for a name that breaks these rules and 13 when the account could not be updated. Nakama's own account update (`PUT /v2/account`) can also set a display name; a before-hook in the same module holds it to the same rules. The server cannot check the lifebar's characters, which only the game knows. A name with characters a game's lifebar cannot draw (stored by a modified client, or chosen in a game with another lifebar) shows the character's name on that game's fight screen, and the lobby screens leave those characters out.

A lobby reads a member's name from the account when the member joins, so a new name shows in the next lobby joined. An account without a display name has never chosen a name: lobbies show its username, cut to 16 characters; the fight screen shows the character's name; and the lobby screens ask for a name on the first visit to lobby search with that account in a session. The NAME item of lobby search changes it later. When an account is created, before-hooks on Nakama's authentication leave out a username that Nakama would refuse (one taken by an account, over 128 bytes, or with a control character or the pair `[]`), so that Nakama generates one instead of refusing the sign-in. An email sign-in without an email address, which signs in to an existing account by username and password, keeps its username.

```lua
-- Emits "account" with payload user_id, username and display_name (empty
-- until a name has been chosen), or with error.
nakama.getAccount()
-- Emits "account_name" with payload.display_name, or with error and
-- payload.reason: invalid (the server refused the name) or failed.
-- payload.name is the name asked for, which tells a late reply to an
-- earlier request from this one.
nakama.setAccountName("KAI")
-- The online name as last read or set ("" before either), and the username.
nakama.displayName()
nakama.username()
-- The characters of a name that the lifebar's name fonts cannot draw, each
-- once and separated by spaces ("" when the lifebar can show the name);
-- characters outside ASCII are written as code points.
nakama.nameMissing("Kaié")   --> "U+00E9"
-- Reads other accounts. Emits "users" with payload.users, a list of
-- user_id, username and display_name, or with error.
nakama.getUsers({user_id1, user_id2})
```

### Online names on the fight screen

During an online match, the fight screen shows each player's online name in place of the name of the character that player is playing as: in the first name slot of each side, which holds the current character in Turns and the leader in Simul and Tag (a partner who tags in becomes the leader). The name uses that slot's element and font in the lifebar. The other name slots, the list of Turns characters still to come, and the versus and victory screens keep the characters' names, and characters keep their own names for their code (`ModifyPlayer` `lifebarname`, name triggers). A player without an online name shows the character's name, and so does a name the slot's font cannot draw completely.

The names are display state only and never part of the rollback state. The online scripts set them for each online match: the lobby screens from the lobby's members (the pairing's player 1 is on side 1), and online matchmaking from the two accounts (`nakama.getUsers`; the matchmaker's first player hosts and starts on side 1). With the players' user IDs, a ranked set that switches sides moves the names with the players. The names are per side, so they show in a fight between the two players; a co-op fight of a matchmade session (both players on side 1, the CPU on side 2) keeps the characters' names. A lobby match's replay stream carries the names, so its spectators see them too. Names show only in netplay, live replays and match replays (which record them, see [Match replays](#match-replays)), so names left set cannot reach an offline match.

```lua
-- The names for the players on sides 1 and 2 ("" keeps the character's
-- name), with their user IDs when known; without arguments, clears them.
nakama.setMatchNames("KAI", "ElPeleador", p1_user_id, p2_user_id)
nakama.setMatchNames()
-- The names set for the players now on sides 1 and 2 ("" for none).
local p1, p2 = nakama.matchNames()
```

## Lobbies

A lobby is an authoritative Nakama match (`nakama/modules/ikemen_lobby.lua`) where up to eight members gather and play one-on-one matches in turn. The lobby keeps the members, their ready states and the settings, and decides who plays whom; it does not run any gameplay. The two players of a pairing open a P2P netplay session between themselves with the steps of [Online sessions](#online-sessions), play one match, report the result to the lobby and return to the lobby room. Lobby matches do not offer the rematch choices of [Online rematch coordination](#online-rematch-coordination).

A member's client receives the lobby's state whenever it changes: the members, the phase, the settings, the pairing being played with its sequence number `seq`, and the next pairing. It also receives events (chat messages, notices, errors), and it acts by sending commands (`ready`, `chat`, `settings`, `start`, `kick`, `host`, `member`, `link`, `watching`, `watch`, `pair_failed`, `no_contest`) and match results. Members who are not playing can watch the match being played ([Watching a lobby match](#watching-a-lobby-match)). [Lobby Lua API](#lobby-lua-api) lists the state, events and commands.

The lobby screens that players use (`external/script/lobby.lua`) are described in [lobby-screenpack.md](lobby-screenpack.md). This section describes the lobby itself, for those screens and for any other lobby UI.

### Members, host and room IDs

Members are listed in the order they first joined; a member who leaves and comes back keeps that place. The member who creates a lobby is its host. When the host leaves, the member listed first becomes host, and the host can hand the role to another member. Only the host changes the settings, starts play when the lobby waits for the host, and removes members; a removed member cannot rejoin that lobby.

Every lobby has a room ID of six characters (letters and digits, without I, O, 0 and 1). Room ID lookups ignore case, spaces and dashes. A public lobby's listing carries what lobby search shows: its name, comment, room ID, host, the host's region, phase, whether it has room, its rules, and its members' names with their tags. A private lobby's listing carries only its game and build, member count, size, format and `max_games`, so a private lobby can only be found with its room ID, and the server refuses to let anyone join it without the room ID.

Joins with a different game or build identity (`game` and `build` of the server profile) are refused, when the lobby has one. A lobby ends when its last member leaves, and a lobby that nobody joins ends after 60 seconds; its room ID is released.

### Settings

The creator passes the settings as a table, and the host changes them with the `settings` command. A missing field keeps its current value (the default, when creating). Numbers out of range are clamped, an unknown `format` becomes `queue`, a `max_games` below 1 or not a whole number becomes 3, `private` is on only for `true`, and other invalid values keep the current value.

| Field | Values | Default |
|---|---|---|
| `name` | Up to 24 characters | `IKEMEN Lobby` (the lobby screens use the creator's name) |
| `comment` | Up to 40 characters | Empty |
| `size` | 2–8 members | 8 |
| `format` | `queue`, `winner_stays_on` (`winner_stays` is accepted), `round_robin`, `bracket` | `queue` |
| `max_games` | 1–99: the winner-stays limit of straight wins | 3 |
| `rounds` | 0–9 rounds to win a match; 0 ("Default") uses the lobby's `rules` below (the host's options) | 0 |
| `time` | Round time of 10–999 seconds; 0 ("Default") uses the lobby's `rules`; -1 has no time limit | 0 |
| `teams` | `any`, `single` (single mode only) | `any` |
| `stage` | `select`, `random` | `select` |
| `start` | `auto` (play begins when players are ready), `host` (play begins when the host starts it) | `auto` |
| `interval` | 3–30 seconds between a result and the next match | 5 |
| `private` | `true`, `false` | `false` |
| `watch` | 0–10: seconds a watched match runs behind the players; 0: nobody can watch | 3 |
| `rules` | The other rules of the lobby's matches: `rounds`, `time`, `life`, `game_speed`, `max_draw_games`, `auto_guard`, `guard_break`, `dizzy`, `red_life`, with the ranges of [Ranked rules](#ranked-rules), and `v` (1, the version); invalid fields are left out | None |

The lobby's rules are its host's: the lobby screens send the host's own game options as `rules` whenever the host creates the lobby or changes its settings, and settings from an older game (without `rules`) keep the rules there were. In each pairing, the game that hosts the netplay session (player 1) puts the lobby's rules, with `rounds` and `time` where they are not 0, in the settings it sends the other game (`setNetplayMatchRules`, see [Lua API](#lua-api)), so both play by the lobby host's rules, not by player 1's options. With an older player 1, or on an older server, which keeps no `rules`, player 1's options apply as before; both games always agree.

Quick matches (unranked matchmaking) and the host/join P2P of the netplay menu play by the options of the game that hosts the session, which the other game applies for the session.

The host can change the settings while no match is being played or shown and no tournament is running. The size cannot drop below the member count. Changing the format starts the rotation over: the line is rebuilt in the order the members first joined, and any tournament is cleared.

`nakama.createLobby` also accepts the fields that the first version of the lobby module used (before settings and room IDs): top-level `name`, `format`, `max_games`, `max_players` (the size), and `rules.max_games` and `rules.rounds`. They fill in settings that the `settings` table does not give.

### Ready states and phases

A member is ready or not; only ready members are paired. A member stays ready after a match, so a lobby keeps rotating without anyone readying up again. A ready member who is still watching the previous match keeps the turn: a match of theirs starts when they stop watching. Three cases set members not ready: a match that broke off after the session started, for example because a player backed out at character select (both players); backing out while the connection opens (that player); and the end of a tournament (every member).

A lobby is in one of four phases:

| Phase | Meaning |
|---|---|
| `waiting` | No match is being played. The lobby waits until the next pairing's players are ready and, with `start = host`, until the host has started play. |
| `playing` | The current pairing is playing. A match that runs over 20 minutes ends without a winner (`timeout`). |
| `results` | A match has ended. The result is shown for `interval` seconds; then the next pairing starts if both of its players are ready. |
| `finished` | A round-robin or bracket tournament is over; members ready up for the next one. |

### Formats

`queue` and `winner_stays_on` are the queue formats, in which members play in turn; `round_robin` and `bracket` are the tournament formats.

- `queue`: members stand in line in join order. The first two ready members in line play; afterwards both go to the back of the line. Members who are not ready keep their place and are skipped. New members join at the back.
- `winner_stays_on`: as `queue`, but the winner stays on against the next ready member in line until reaching `max_games` straight wins, and then goes to the back too. The loser goes to the back. A winner who is not ready when the next match is due gives up the seat.
- `round_robin`: a tournament in which every entrant plays every other entrant once.
- `bracket`: a single-elimination tournament; with an odd number of entrants in a round, the last one gets a bye.

A tournament starts when every member is ready (`start = auto`, at least two members), or when the host starts it with at least two members ready (with either start setting). Its entrants are the members who are ready at that moment, in the order they first joined; members who join later wait for the next tournament. Each tournament match waits until both of its entrants are ready. An entrant who leaves forfeits: in a bracket, the opponent advances, and in round robin, the entrant's remaining matches are skipped.

A bracket is won by the last entrant standing. A round robin is won by the entrant with the most wins; when several share the most wins, it ends without a single winner and the state lists them (`tournament.tied`). The end of a tournament sets every member not ready, so the next tournament starts only when members ready up again.

Wins and losses are counted per member for as long as the lobby exists; matches without a winner do not count. Lobby results are not verified: the first report of a pairing counts. They affect only the lobby's rotation and win-loss records, not ratings.

### Matches without a winner

| Reason | When | Effect |
|---|---|---|
| `draw` | The match ended in a draw. | Queue formats: both players go to the back of the line, and a winner-stays champion loses the seat. Tournaments: the match is played again; after a second match without a winner, a bracket advances the first-listed entrant and round robin skips the match. |
| `aborted` | The session broke off after it started (a player backed out at character select, quit, or lost the connection). | As `draw`, and both players are set not ready. |
| `cancel` | A player backed out while the connection opened. | As `draw`, and that player is set not ready. |
| `p2p`, `session_failed` | The players could not connect, or the netplay session could not start (for example because the two games' content differs). | Queue formats: both players keep their place at the front of the line (a winner-stays champion keeps the seat), and the lobby does not pair these two players again. Tournaments: as `draw`. |
| `left` | A player left the lobby during the match. | Queue formats: the remaining player keeps their turn at the front of the line. Tournaments: the player who left forfeits, which counts as a win for the other player. |
| `timeout` | The match ran over 20 minutes. | As `draw`. |
| `disputed` | The two players reported different winners. | As `draw`. |
| `unconfirmed` | One player reported a winner and the other did not report within 90 seconds. | As `draw`. |

Both players' games report the winner of a match, and the lobby counts it only when the two reports agree. A player who leaves before reporting is handled as `left`, so the report of the player who stayed stands. A server can go back to the older rule, in which the first report counts, with `IKEMEN_LOBBY_RESULTS=single` (see [Limits and switches for a server host](#limits-and-switches-for-a-server-host)).

### Chat

Members chat through the lobby (the `chat` command). A message has at most 80 characters, control characters are removed, and each member can send one message per half second; a faster message is refused with an error event ("Slow down"). The lobby screens draw messages, names and lobby names as typed: a `\n` typed by a player is two characters, not a line break. The lobby also sends notices when a member joins, leaves, is removed or becomes host, and when the host changes the settings or starts play. Muting is done by the client: the lobby screens hide a muted member's messages on that machine only.

### Connection quality, connection type and region

Each member's client measures its round trip to the server (`nakama.ping()`, every 3 seconds in the lobby screens) and reports it to the lobby (the `member` command) when the number of bars it shows changes, and at most every 15 seconds when it moves by 20 ms or more; the lobby shows it to every member. The client also reports its region (the server profile's `region`, cut to 8 characters; the host's region is the lobby's region in lobby search) and its connection type (below).

Two players who play each other also measure the round trip between them. While their P2P path is open, each side pings the other over it every second, and the engine reports the smoothed round trip to the lobby (the `link` command): after three answers, and then when it has moved by at least 10 ms and by a fifth, at most every 5 seconds. The lobby accepts the report only from the two players of its current match, and keeps the last value for each pair of members as long as both stay. The lobby screens show it in place of the server round trip in the slots of members this player has played, and show the current players' value in the in-game panel. The server round trip only approximates the connection between two members who have not played each other yet.

The connection type is `wired`, `wifi`, `mobile`, or empty when unknown. The engine reads it from the operating system, for the network interface that carries the connection to the server:

| System | Source |
|---|---|
| Linux, Android | `/sys/class/net/<interface>`: the wireless and phy80211 entries, the device type in `uevent`, the interface name (`wlan*`, `wlp*`, `rmnet*`, `eth*`, `enp*` and similar), then whether it is a device-backed Ethernet interface |
| Windows | The adapter's interface type (Ethernet, IEEE 802.11, mobile broadband). VPN and virtual switch adapters, which Windows lists as Ethernet, are unknown. |
| macOS | The device's hardware port (`networksetup -listallhardwareports`) |
| Other systems | The interface name |

Each player's game reports its own type; the server does not verify it. The type describes the link from the player's machine to the next device only: a machine wired to a Wi-Fi extender or a powerline adapter reports wired, a laptop on a phone's hotspot reports Wi-Fi, a phone shared over USB appears as the Ethernet adapter it presents, and a connection through a VPN is usually unknown. The `-nakama-connection wired|wifi|mobile` command-line option replaces the detected type, for testing several clients on one machine.

### Connection telemetry

The `link` command also names the route the players' P2P session runs over, and how many times it moved to a higher-ranked route (`upgrades`: a session that started on the relay and later found a direct path counts one; falling back to a relay does not count). The route names say which way connected:

| Route | Way |
|---|---|
| `direct-host` | a host candidate: the other player's local address (same network) |
| `direct-vpn` | a host candidate on an overlay network or VPN (Hamachi, Radmin, Tailscale, ZeroTier) |
| `direct-srflx` | the address a STUN server saw (server-reflexive): ordinary hole punching |
| `direct-prflx` | an address learnt from the other player's own packets (peer-reflexive) |
| `direct-predicted` | a port guessed for a NAT that gives each destination a port of its own |
| `direct-router` | a port the router opened (PCP, NAT-PMP or UPnP) |
| `direct-ipv6` | the IPv6 socket |
| `relay-udp` | the server's UDP relay |
| `relay-ws` | the relay over the realtime socket (the server's relay match, or a Nakama relayed match) |

The game sends the command when the route is first known (after three pings) and again at once whenever it changes. In a lobby it goes to the lobby as before; in a ranked or quick-match session it goes to the session match, on the lobby command op code, and the session keeps it to itself. A game from before the telemetry sends no route, and a server from before it ignores the field (a session from before it passes the command on to the other player, whose game ignores it).

Each game picks its route on its own, so the two players' reports can differ for a while (one side already left the relay). The lobby and the session keep each player's latest report, and the pair's route is the lower of the two: relayed while either side is; when both are direct but name the route differently, the report of the player with the lesser user id names it. The lobby keeps that route with the pair's round trip and adds it to the current match in its state (`current.link_route`, and `current.link_kind`: `direct`, `relay` or `""`), which the lobby screens show beside the round trip (`room.match.route`, see [lobby-screenpack.md](lobby-screenpack.md)). Both the lobby and the session log one line at INFO level, in the server's log, when a pairing's route is first reported and each time it changes, at most 12 lines a pairing and then one saying the route keeps changing (`nakama/modules/ikemen_telemetry.lua`):

```
ikemen lobby: pairing seq=3 alice-bob route=direct-srflx rtt=42 upgrades=0 id=<lobby match id>
ikemen session: pairing seq=1 carol-dave route=relay-ws rtt=95 upgrades=0 id=<session match id>
```

`seq` is the lobby's pairing number (a session's set number in a session), followed by the two players' usernames. A pairing that moved from the relay to a direct path logs a second line with the new route and `upgrades=1`. To count how matches connect, take the server's log (Nakama writes JSON lines; the message is the `msg` field):

```sh
# every route reported, first and changed
grep -o 'pairing seq=[^"]*' server.log | grep -o 'route=[a-z0-9-]*' | sort | uniq -c
# the route each pairing ended on: the last line of each lobby or session and seq
grep -o 'ikemen [a-z]*: pairing seq=[^"]*' server.log |
  awk '{ id = $NF; key = $2 " " $4 " " id; route[key] = $6 } END { for (k in route) print route[k] }' | sort | uniq -c
# pairings that started on a relay and moved to a direct path
grep -c 'pairing seq=.*route=direct-[a-z0-9]* .*upgrades=[1-9]' server.log
```

Both players report, so a pairing logs one line for its first route however many of them report it. A pairing that never connects logs nothing. The route is what the games report; the server does not verify it.

### A lobby match

When the lobby's current pairing (`state.current`) names this player and has a new `seq`, the lobby screens:

1. call `nakama.setPairing(peer, is_host)` (the pairing's player 1 hosts), set how the match is published with `nakama.setReplayPublish` (player 1 publishes when the lobby's `watch` setting is above 0, with that delay), and call `online.f_openSession(true, is_host)`; if that fails, they send `pair_failed` with the reason, and if the pairing ends meanwhile (the other player backed out or reported a failure), they stop waiting and return to the room;
2. set the lobby's rules for the session (`setNetplayMatchRules(lobby.f_matchRules(settings), 'lobby')`, used when this game hosts), run `synchronize()` and one match in game mode `netplaylobby`, with the rules from the lobby's settings (`lobby.f_setupMatch`), through `external/script/lobby_match.lua`, which adds the chosen characters to the match description (`nakama.setReplayInfo`) when the fight starts;
3. end the session with `exitNetPlay()` and `online.f_endSession()`, which closes the P2P socket but keeps the player in the lobby, and restore the default publishing;
4. report the winner with `nakama.reportLobbyResult(winner, loser, seq)`, or send `no_contest` with `draw` or `aborted`, or, when `synchronize()` failed, `pair_failed` with `session_failed`.

Both players report; the lobby applies the first report of a pairing and ignores reports for other pairings.

### Watching a lobby match

With a `watch` setting above 0, members who are not playing can watch the match being played. The pairing's player 1 publishes the match's replay stream (see [Replay streaming](#replay-streaming)) with a delay of `watch` seconds, and the lobby relays it to every member but the two players. The lobby takes stream messages only from the pairing's player 1, and drops a header over 16 KB or another message over 8 KB. With `watch` set to 0, nothing is published or relayed. The state's `current.watch` becomes true once the match's stream has started.

The lobby keeps the current match's stream messages, all streams of a Turns match included, until the next match starts: up to 2500 messages and 8 MB, enough for a 20-minute match. Past either limit, it still relays the stream, but refuses the late watchers described next. A member who did not receive the stream from its start, for example one who joined the lobby during the match, sends the `watch` command and receives the kept messages from the first header on, eight per server tick: 80 messages per second, about 40 seconds of play per second, which stays within Nakama's default outgoing queue of 64 messages per session. Messages relayed meanwhile may arrive twice; the client keeps one copy of each frame. A member who watches sends `watching` (true, and false when done), and the lobby shows the member's state as `watching`.

A spectator needs the same game content as the players, or the replay would not reproduce the match. The stream header carries the content fingerprint (see [Game compatibility](#game-compatibility)), and a spectator whose fingerprint differs cannot start watching. Lobbies already refuse members of another game or build, so the fingerprint catches differences within one game and build, such as another screenpack, roster or engine version.

#### Direct watch links

Watch links are off unless both players turn them on: `Netplay.DirectWatch` in `config.ini` (`DirectWatch = 1` in the `[Netplay]` section; there is no options-menu entry yet) is 0 by default. A link opens only when the match's host and the watcher both have it on. With it off, a host refuses every link before it sends anything, and `nakama.startWatchLink` refuses too; the watcher then gets the match through the lobby, exactly as it would without links. It is a setting of each player's own, never taken from the other game. The reason it is off: like a direct fight, a link needs each side to know the other's addresses, so **the host learns the watcher's IP addresses and the watcher learns the host's** (the public address and port, the addresses on their own network and their IPv6 addresses). Through the lobby, a watcher learns no player's address.

A member who watches a match can take its stream straight from the match's host (the pairing's player 1) instead of through the server: `nakama.startWatchLink(player1)` opens a watch link, a P2P session of its own between the two (signals with `purpose = "watch"`, which never reach the players' own session). It uses the direct rungs of the connection ladder only: IPv4, IPv6 and a router port; the server relay stays for the two players, and a watcher with no direct way keeps the lobby's relay. On the link's reliable stream the host sends, out of what it kept of the current match (the lobby's limits: 2500 messages, 8 MB), its segment headers and its newest messages (about 32 KB), paced at about 48 KB/s and one new link at a time so the host's own netplay traffic never waits behind them, and then every message it publishes, each one framed as a 4-byte length, the message's 4-byte op code and its JSON. The older messages the watcher already has: the lobby relays everything to it until the link carries the stream. The watcher stores them as it stores the lobby's copies, one copy per stream and frame, so receiving both changes nothing.

The lobby screens start the link as soon as the match's stream starts, which may be before the host publishes: the host ignores the link's signals until it hosts the current match and publishes, and the watcher keeps signalling, starting a new session after each one gives up, for up to 90 seconds; a link that never connects ends quietly, and the stream keeps coming through the lobby.

Once a header arrives over the link, the watcher sends `watch_p2p` (`on = true`), and the lobby stops relaying the stream to it. When the link ends, whether it dropped or `nakama.stopWatchLink()` closed it, the watcher sends `watch_p2p` (`on = false`) and, while the match the link carried is still the current one, `watch` with the match's seq: the lobby relays the stream again and sends the kept messages from the first header on, which fills what neither path delivered in between. A new match and leaving the lobby clear the flag. A host serves at most 8 watch links at a time, about 6 KB/s of upload each; more watchers watch through the lobby. A host closes a link 30 seconds after its match ended, at once when the watcher plays the current match or left the lobby, or when the watcher fell more than about 10 MB behind. `nakama.status().watch_links` counts the host's open links, and `nakama.replayStatus().transport` says how the watched stream arrives.

The lobby screens' spectator loads the fight from the stream: the characters, palettes and team modes from the match description, and the stage from the header. It applies the players' synchronized settings and the lobby's rules, as the players' games did, and plays the match without the victory and results screens. [lobby-screenpack.md](lobby-screenpack.md) describes the screens.

### Lobby Lua API

```lua
-- Create a lobby. Emits "lobby_created" with match_id, and payload.code
-- with the room ID; the creator then joins it.
nakama.createLobby({settings = {name = "Casual Sets", size = 4, format = "queue"}})

-- List lobbies. Emits "lobby_list"; its payload is a list of matches, each
-- with label_data, the decoded listing. All lobbies are listed, private ones
-- and other games' included; the lobby screens show only public lobbies of
-- their own game and build. The optional arguments are the Nakama match
-- listing's: listLobbies([query[, label[, min_size[, max_size[, limit]]]]]),
-- by default "+label.kind:ikemen-lobby", "", 1, 8, 100.
nakama.listLobbies()

-- Resolve a room ID (emits "lobby_found" with match_id), then join with it.
nakama.findLobby("K7M2QX")
nakama.joinMatch(match_id, nil, {code = "K7M2QX"})

-- The joined lobby's latest state and its version. Given the version of the
-- previous call, it returns nil while nothing has changed.
local state, version = nakama.lobbyState(last_version)

-- Chat messages, notices, errors and removal since the last call, oldest first.
for _, ev in ipairs(nakama.lobbyEvents()) do end

-- Commands.
nakama.lobbySend("ready", {ready = true})
nakama.lobbySend("chat", {text = "gg"})

-- The winner of the pairing numbered seq (state.current.seq).
nakama.reportLobbyResult(winner_user_id, loser_user_id, seq)

-- Measure the server round trip; nakama.status().rtt_ms has the result.
nakama.ping()
```

The lobby screens handle `lobby_list`, `lobby_created` and `lobby_found` with handlers named `lobby`, so another script's handlers for these events (unnamed, or under another name) do not replace them.

Lobby state:

| Field | Content |
|---|---|
| `phase`, `phase_remaining` | The phase, and the seconds left in the results phase. |
| `code`, `host` | Room ID and the host's user id. |
| `started` | Queue formats: play has started. Tournament formats: a tournament is running or over. |
| `settings` | The settings table. |
| `members` | In join order: `user_id`, `username`, `name` (what lobbies show: the online name, or the username until one is chosen), `display_name` (the online name, empty when none), `ready`, `state` (`standby`, `ready`, `next`, `playing`, `watching`), `ping` (milliseconds, -1 unknown), `region`, `connection` (`wired`, `wifi`, `mobile`, or empty when unknown), `links` (the members with whom this member has a measured direct round trip: user id → milliseconds), `watching`, `wins`, `losses`, `host`. |
| `current` | The pairing being played: `player1`, `player2`, `player1_name`, `player2_name`, `seq`, `elapsed` (seconds), `link` (the players' direct round trip in milliseconds, once measured), `watch` (the match's stream has started). |
| `next` | The next pairing, when known: `player1`, `player2`, `player1_name`, `player2_name`. |
| `queue` | Queue formats: the line, as user ids. |
| `streak` | Winner stays: the champion's `user_id` and straight wins (`count`). |
| `last_result` | `seq`. For a win: `winner`, `loser`, `winner_name`, `loser_name`, `streak`, and `forfeit` when a tournament entrant left. For a match without a winner: `no_contest`, `reason`, `player1`, `player2`, `player1_name`, `player2_name`. |
| `tournament` | Tournament formats: `started`, `finished`, `round`, `match_index`, `winner`, `winner_name`, `tied` and `tied_names` (a round robin without a single winner), `entrants`. Once a tournament has started (and after it finished, until the next one starts), the chart the room's BRACKET screen draws: `entrant_names` (in `entrants`' order, kept for entrants who left), and per match `a`, `b` and `winner` as indices into `entrants` (`b` absent for a bye, `winner` absent until decided). Round robin: `schedule` (every match in playing order; `skipped` when an entrant left or the match was given up on) and `schedule_index` (the match due). Bracket: `rounds` (round 1 first, each a list of matches, the current round last). Servers before these fields send none, and the room then offers no chart. |

`player_count`, `players`, `format`, `max_games`, `seq` and `current_match` are also sent, for clients written for the lobby module's first version.

Lobby events (`nakama.lobbyEvents()`):

| `kind` | Fields |
|---|---|
| `chat` | `user_id`, `username`, `name`, `text` |
| `notice` | `notice` (`joined`, `left`, `host`, `kicked`, `settings`, `start`), `user_id`, `username`, `name` |
| `error` | `error`: why a command or result was refused |
| `kicked` | This client was removed from the lobby. |

Commands (`nakama.lobbySend(kind, fields)`):

| `kind` | Fields | Sent by |
|---|---|---|
| `ready` | `ready` | Any member |
| `member` | `ping`, `region`, `connection` | Any member |
| `link` | `peer`, `rtt` (milliseconds) | The engine of a player of the current match, while its P2P path to `peer`, the other player, is open |
| `watching` | `watching` | Any member |
| `watch` | `seq` (optional: the pairing to watch) | A member who is not playing |
| `watch_p2p` | `on` | The engine of a member who is not playing, when its watch link starts (`true`) or stops (`false`) carrying the stream |
| `chat` | `text` | Any member |
| `settings` | `settings` | Host |
| `start` | | Host |
| `kick` | `user_id` | Host |
| `host` | `user_id` | Host |
| `pair_failed` | `seq`, `reason` (`p2p`, `session_failed`, `cancel`) | The pairing's players |
| `no_contest` | `seq`, `reason` (`draw`, `aborted`) | The pairing's players |

## Tournaments (phase 1)

`ikemen_tournament.lua` is a tournament server: it holds an event's entrants, seeding, bracket and results, and is the only judge of them. An organiser makes a tournament, enters or imports the entrants, sets the format and the separation rules, opens check-in, starts it (which locks the bracket), and records results; players check in and claim the results of their own sets. The brackets, seeding and separation are plain Lua with no Nakama calls (`ikemen_tournament_core.lua`), tested offline with a fixed random seed.

This section is the first phase: the tournament itself and its RPCs, which organisers can use with `curl` or a tool of their own (the game's own TOURNAMENTS screens use them too, see [The game's tournament screens](#the-games-tournament-screens)). [Phase 2](#tournaments-phase-2-setups-calls-and-the-venue-board) adds the venue (setups, calls of sets to them, the setups' own reports, the venue board), players' self sign-up, the event's match rules and a best-of per stage, and the RPCs the game's tournament screens use. There is no bracket-site sync yet (start.gg, Challonge), but the export keeps stable entrant and set IDs, round numbers and scores, so that a later sync can map to them.

Tournament results never change ranked ratings, on any server, and there is no tournament rating: the module writes only its own collections, and communities keep their own rankings from the export. Ratings are a server's own. Only a game's official servers count towards its ranking; an organiser's own server (unofficial, see [Running a tournament on a LAN](#running-a-tournament-on-a-lan)) can keep a ranking system of its own.

### Formats

| `format` | What it is |
|---|---|
| `single` | Single elimination. |
| `double` | Double elimination: winners' and losers' brackets, then the grand final (`GF1`). With `grand_final_reset` (on by default), a second grand final (`GF2`) is played when the losers' side wins the first. |
| `pools` | Round-robin pools, then a bracket: players are snake-seeded into the pools (1 2 3, 6 5 4, 7 8 9, ...), every pair of a pool plays once, and the top `advance` of each pool go to a single or double elimination bracket (`bracket`; a disqualified player's place goes to the next of their pool), placed by pool rank: the pool winners are the bracket's top seeds, so they meet late, and two players of one pool are kept apart until the final two by default (`pool_until`). |
| `swiss` | Rounds of players with equal records (`swiss_rounds`, by default the rounds a single elimination bracket of the same size would have). Players meet someone of their score; nobody plays the same opponent twice when it can be avoided; with an odd number of players, the bye goes to the lowest-ranked player who has not had one, and nobody gets two while it can be avoided. A bye counts as a win. |

With `redraw` (the "mystery" option), the survivors are paired again at random once each round is over: the next opponent is not known until the round before has ended. It fits single elimination and Swiss. In double elimination, where a loser drops to is fixed by the bracket, so a redraw only shuffles the players of the same round. The separation rules hold in every draw. The draws come from the tournament's own seeded random generator (`seed`, by default the tournament's ID), so the same results always give the same draws.

### Seeding and separation

The seeding order is the organiser's seeds first (`seed`, lowest first), then `points` (highest first: a community's own ranking points, or the players' ranked ratings with `use_ratings`), then the order of entry. The bracket is the standard one: 1 plays the lowest seed, 2 the second lowest, and so on, so the top seeds can meet only late, and the byes of a bracket that is not full go to the top seeds.

Separation rules keep players apart until a set number of players is left (for example `team_until: 16`: players of one team do not meet before the top 16). The values are 0 (off) or a power of two from 2 to 1024. In priority order:

1. The organiser's keep-apart pairs (`keep_apart`, each with its own `until`, or `keep_apart_until`, 2 by default: not before the final).
2. The top seeds in different sections (`top_apart`: the top N seeds, 0 or 2 to 64, in different quarters for 4, eighths for 8, or different pools).
3. Players of the same pool, in the bracket after pools (`pool_until`, 2 by default).
4. The same team or crew (`team_until`).
5. The same region (`region_until`).

The bracket starts from standard seeding, then swaps players within the same seed tier (1, 2, 3–4, 5–8, 9–16, ...) until every rule holds, which moves seeds as little as possible. When the rules cannot all hold, the lowest-priority rule still broken is relaxed, and the view tells the organiser which, with the pairs that break it (`relaxed`). A rule with more pairs than the server looks at in one request (20,000) is relaxed at once, with `too_many`. In pools, every rule keeps its players in different pools. In Swiss, keep-apart pairs, teams and regions are kept from meeting when the pairing allows it, after rematches. A team or region with more than half the players gives way at once, and so does a rule the pairing cannot make hold within the work the server does for one round.

The team used is the organiser's entry for the entrant; without one, the team the player gave at check-in. The same goes for the tag. A check-in without a `tag` or `team` (an organiser's, for example) keeps the one the player gave before; `""` clears it.

Until the tournament starts, the organiser can swap players by hand (`swap`); the view reports any rule a swap breaks (`draft.broken`). A change to the entrants or the rules places the bracket again and drops the hand moves (the answer's `notes` says so).

### Roles

- **Organisers:** the tournament's creator and its admins (up to 16 user IDs, which only the creator changes). A call with the server's runtime HTTP key (`runtime.http_key`, no player session) is an organiser of every tournament.
- **Players:** an entrant is linked to a player when an organiser gives it the player's Nakama user ID (`user_id`). A linked player checks in, and claims the results of their own sets. Players sign up by themselves only when the organiser allows it (`signup`, see [phase 2](#self-sign-up)); otherwise an organiser enters them.
- **Everyone else** signed in reads tournaments (`get`, `list`, `export`). Only organisers see the user IDs entrants are linked to, the players' claims and the separation reports.

### RPCs

All take a JSON object and answer one. A player calls them with their session; an organiser with their session or the runtime HTTP key.

| RPC | Payload | Answer | Who |
|---|---|---|---|
| `ikemen_tournament_create` | `{name, game, format, options, rules_text, rules, admins, entrants, starts_at, starts_in, checkin_minutes, series}` | the view | Anyone (in `list` mode, the listed organisers) |
| `ikemen_tournament_get` | `{id, since}` | the view (with `since`, `default_rules` and `default_best_of`), or `{unchanged, since}` | Anyone |
| `ikemen_tournament_list` | `{state, limit, cursor, organiser, mine, upcoming, series}` | `{tournaments, cursor, features, now, default_rules, default_best_of}` | Anyone |
| `ikemen_tournament_update` | `{id, name, game, rules_text, format, options, admins, add, remove, edit, import, replace, keep_apart, checkin, use_ratings, swap, rules, requests, starts_at, starts_in, checkin_minutes, series}` | the view, with `notes` | Organisers (`{id, series: ""}` alone: an organiser of its series too) |
| `ikemen_tournament_checkin` | `{id, tag, team}`, or `{id, entrant}` (organisers) | the view | The linked player, organisers |
| `ikemen_tournament_start` | `{id}` | the view, with `notes` | Organisers |
| `ikemen_tournament_report` | `{id, set, winner, scores, dq, no_show, override, undo, confirm, claim}` | the view, with `result` | Organisers; the set's players (claims) |
| `ikemen_tournament_dq` | `{id, entrant}` | the view | Organisers |
| `ikemen_tournament_redraw` | `{id}` | the view, with `redrawn` | Organisers |
| `ikemen_tournament_export` | `{id, format}` | `{json}`, or `{entrants, sets, standings}` | Anyone |
| `ikemen_tournament_delete` | `{id}` | `{deleted}` | The creator (or the HTTP key) |

Every view also carries `starts_at`, `starts_in`, `checkin_minutes`, `can_delete`, `features` and `now`, and a tournament of a series `series` and `series_name` (see [phase 4](#tournaments-phase-4-schedules-and-series)). The series RPCs (`ikemen_tournament_series_save`, `_delete`, `_get` and `_list`) are in phase 4 too.

**create:** `name` (required, at most 64 characters), `game` (the game ID, as in the game's server profile, at most 64; needed for `use_ratings`), `format` (`single` by default), `options`, `rules_text` (the event's rules for players, at most 4,000 characters, line breaks allowed), `admins` (user IDs), `entrants` (a list, as `add`), a start time and check-in window (`starts_at` or `starts_in`, and `checkin_minutes`) and a series to join (`series`; see [phase 4](#tournaments-phase-4-schedules-and-series)). Other fields are ignored. `options`:

| Option | Default | Range |
|---|---|---|
| `grand_final_reset` | `true` | Double elimination. |
| `pools`, `pool_size` | pools of about 6 | `pools` 2–128 (or `pool_size` 3–32 picks the count). Each pool needs more players than `advance`. |
| `advance` | 2 | 1–16 players of each pool go to the bracket. |
| `bracket` | `single` | `single` or `double`, the bracket after pools. |
| `swiss_rounds` | as a bracket of the same size | 1–30, and at most one fewer than the players (as many as the players when their number is odd). |
| `redraw` | `false` | Single, double and Swiss. |
| `best_of` | the server's ranked `best_of` for the game, or none (see [Default rules](#default-rules)) | An odd number, 1–99: with it, a reported score must give the winner `(best_of + 1) / 2` games. |
| `pools_best_of` | `best_of` | An odd number, 1–99, for the pools' sets (the `pools` format only). |
| `top_size` | 0 (none) | 0, 4, 8, 16, 32 or 64: the top cut of the bracket (see [phase 2](#best-of-per-stage-and-the-events-match-rules)). |
| `top_best_of` | `best_of` | An odd number, 1–99, for the top cut's sets, grand finals included. Needs `top_size`. |
| `signup` | `closed` | `closed`, `request` or `open`: players' self sign-up (see [phase 2](#self-sign-up)). |
| `seed` | the tournament's ID | A number or text, the draws' random seed. |
| `separation` | | `{team_until, region_until, pool_until, keep_apart_until, top_apart}`, see above. |

**Entrants** (`add`, `create`'s `entrants`, `edit`): `name` (required, at most 32 characters, unique in the tournament whatever its case), `tag` (16), `team` or `crew` (32), `region` (16), `seed` (1–9999), `points` (a number; `rating` is taken as points too) and `user_id`. Each entrant gets a stable ID (`e1`, `e2`, ...) that never changes. `edit` is a list of `{id, ...fields}`; `""` clears a seed or points. Once the tournament has started, only names, tags, teams, regions and linked users change.

**update:** every change of one call is made, or none (a refused call changes nothing). `format` and `options` change only before the start; `options` replaces the options (those left out take their defaults). `remove` is a list of entrant IDs (before the start; after it, disqualify). `import` is `{csv = "<text>"}` or `{json = [entrants]}` (or the object the JSON export writes): the columns or fields `name`, `tag`, `team` (or `crew`), `region`, `seed` and `points` (or `rating`), others ignored; a CSV has a header row. With `replace: true` the import replaces the entrants. `keep_apart` replaces the pairs: `[{a, b, until}]` (entrant IDs). `checkin`: `open` (players may check in, and those who have not when the tournament starts are left out), `close`, or `off` (no check-in needed). `use_ratings: true` sets the points of linked entrants from their ranked rating in the tournament's game (it reads the rating and writes none). `swap` is a pair of entrant IDs, or a list of pairs. `admins` replaces the admins (the creator only).

**start:** places the bracket again if it is out of date, leaves out the entrants who did not check in (when check-in was used), gives each entrant their final seed, and makes the first sets. At least 2 entrants. Refused (9) while the host already has `IKEMEN_TOURNAMENT_RUNNING` tournaments running (below).

**One running tournament per host:** the host of a tournament is its creator. A host may have `IKEMEN_TOURNAMENT_RUNNING` tournaments running (1 by default) and many open ones (up to `IKEMEN_TOURNAMENT_PER_ORGANISER`). The server checks this on every change that takes a tournament into running, whoever makes it: a `start` by an admin, or by the HTTP key, is bound by the host's slot, and is refused with code 9 and `You already have a tournament running (<name>). Finish it before you start another` (the other event's name, at most 32 characters; clients match the text before ` (`). Admins help run an event but never hold a slot of their own for it, and tournaments the HTTP key created have no host and no slot. An organiser's `undo` that takes a finished tournament back to running is never refused (results must always be correctable), but it holds the host's slot again until the tournament finishes. Nothing frees a slot but the tournament finishing or being deleted (`delete`). Tournaments that were already running when a server got this rule count, and keep running.

**report:** `set` is a set ID; `winner` is `"a"`, `"b"` or an entrant ID; `scores` is `[a's games, b's games]` (0–99). An organiser's call records the result (`by: "organiser"`); with `dq: true` the loser is disqualified (and forfeits every set after), `no_show: true` records a no-show; `override: true` replaces a result already recorded; `undo: true` takes a result back when no result since depends on it (undo those first); `confirm: true` records the players' claims. A player's call (or an organiser playing the set, with `claim: true`) is a claim: when both players' claims name the same winner (and the same scores, where both gave them), the result is recorded (`result: "recorded"`); until then `"waiting"`; claims that disagree make the set `disputed`, for an organiser to report. A bye, and the forfeit of a disqualified player, are recorded by the server. A set's claims go when its players change (an undo or a redraw) or a result is recorded.

**export:** `format: "json"` (the default) gives the tournament with stable IDs and no user IDs: `{format_version, id, name, game, format, state, phase, options, rules_text, created, started, finished, entrants, sets, standings}`. Each set has `id`, `phase`, `bracket` (`W`, `L` or `GF`; `P` in pools, `S` in Swiss), `round`, `round_signed` (as bracket sites number rounds: losers' rounds negative, grand finals after the winners' rounds), `pool`, `match`, `a`, `b`, `winner`, `loser`, `scores`, `status` and `kind` (`played`, `dq`, `no_show` or `bye`). `format: "csv"` gives three CSV texts with the same columns. Cells that start with `=`, `+`, `-` or `@` get a `'` in front, so spreadsheets do not run them; an import takes it off again.

**list:** `state`: `open`, `running`, `finished` or `all` (the default); `limit` 1 to 100 (20 by default); `cursor`: the previous answer's, for the next page (`""` after the last); `organiser: true` lists only the tournaments the caller organises, `mine: true` those they organise or are an entrant of. Each entry: `{id, name, game, format, state, phase, entrants, created, started, finished, updated, organiser, you}`, `you` being `organiser`, `entrant` or absent (a tournament stored before phase 2 shows `entrant` from its next change). A page can hold fewer than `limit` before the last.

**The view:** `{id, name, game, format, options, rules_text, rules, state, phase, creator, admins, created, started, finished, checkin {open, used}, entrants, sets, standings, organiser, you, since}`; `you` is the caller's own entrant, `rules` the event's match rules, `since` the stored version (`get {since}` answers `{unchanged: true, since}` while it is the same). Organisers also see `requests` (the sign-up requests); a player who sent one sees `requested: true`. Each entrant: `{id, name, tag, team, region, seed, points, linked, checked_in, dropped, absent, final_seed}`, and for organisers `user_id`, `organiser_tag` and `organiser_team`. Each set: `{id, phase, bracket, round, match, pool, a, b, status, winner, loser, kind, scores, by, disputed, next, next_slot, loser_next, loser_slot, gen, done_gen, top, dispute, best_of, round_info}`, `status` being `pending` (a player not known yet), `ready`, `done` or `dead` (nobody will come to it); `gen` is the set's generation while it is ready (a new one each time it becomes ready), `done_gen` the one its result was recorded for, `top` marks the top cut, `best_of` is the set's best-of (none: no fixed score) and `round_info` names its round (`{key, n}`, see [phase 2](#best-of-per-stage-and-the-events-match-rules)). Players see `claim_count`, organisers the `claims`; players see a setup's `dispute` without the setup. Before the start, `draft` is the bracket the tournament will start with (`slots`, or `pools`, or the Swiss `order`, with `moves` and, for organisers, `relaxed` and `broken`); after it, `bracket.seeds`, `pools` and `swiss {rounds, round}`, with the rules each draw relaxed for organisers. Times are Unix times in seconds.

**Standings:** in elimination, by placement (the players knocked out in the same round share it: 5th for the four losers of the quarter-finals of single elimination), then seed; in pools, each pool's table by wins, head-to-head, game difference, games won, then seed, and the bracket's placements come first; in Swiss, by score (wins and byes), head-to-head, Buchholz (the sum of the opponents' scores), game difference, then seed.

Errors: 3 `INVALID_ARGUMENT` (a field is wrong; the message says which), 5 `NOT_FOUND` (no such tournament, entrant or set), 7 `PERMISSION_DENIED` (not an organiser), 8 `RESOURCE_EXHAUSTED` (a cap, or too many requests), 9 `FAILED_PRECONDITION` (not now: the tournament has started, the set is not ready, check-in is not open, or tournaments are off) or 10 `ABORTED` (the tournament kept changing; call again).

### Tournament settings

Nakama runtime environment values (`runtime.env`; Nakama needs a restart to read them):

| Setting | Default | What it does |
|---|---|---|
| `IKEMEN_TOURNAMENT` | `on` | `off` refuses every tournament call. `list` lets only the users of `IKEMEN_TOURNAMENT_ORGANISERS` (and the runtime HTTP key) create tournaments; the admins they name still help run them, and players still read, check in and claim. Any other value is off, with a warning in Nakama's log. |
| `IKEMEN_TOURNAMENT_ORGANISERS` | none | Comma-separated Nakama user IDs, for `list`. |
| `IKEMEN_TOURNAMENT_PER_ORGANISER` | 10 | Open (scheduled or not) or running tournaments one host (the creator) may have (0: no limit). Finished and deleted ones do not count. The HTTP key has no limit. Over it, `create` is refused (8) with `You have N tournaments scheduled or running, the most this server allows. Finish or delete one first`. |
| `IKEMEN_TOURNAMENT_RUNNING` | 1 | Running tournaments one host may have, 0 to 100 (0: no limit). See **One running tournament per host** above. The HTTP key's own events are exempt. |
| `IKEMEN_TOURNAMENT_MAX` | 100 | Open (scheduled or not) or running tournaments on the whole server (0: no limit). A scheduled tournament counts from its creation until it finishes or is deleted. |
| `IKEMEN_TOURNAMENT_SCHEDULE_DAYS` | 90 | How far ahead a start time may be, 1 to 366 days. See [phase 4](#tournaments-phase-4-schedules-and-series). |
| `IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER` | 10 | Series one account may create, 0 to 1000 (0: no limit). Deleted ones do not count. The HTTP key has no limit. Over it, `ikemen_tournament_series_save` is refused (8) with `You have N series, the most this server allows`. |
| `IKEMEN_TOURNAMENT_SERIES_MAX` | 200 | Series on the whole server, 0 to 100000 (0: no limit), the HTTP key's included. Over it, `This server has N series, the most it allows` (8). |
| `IKEMEN_TOURNAMENT_ENTRANTS` | 256 | Entrants per tournament, 2 to 1024. |
| `IKEMEN_TOURNAMENT_REQUEST_BYTES` | 131072 | The largest request, 1024 to 2097152 bytes (a CSV import of 256 entrants is about 20 KB). |
| `IKEMEN_TOURNAMENT_PER_MINUTE` | 30 | Changes (every RPC but get, list, export and floor) one player may make in a minute (0: no limit). |
| `IKEMEN_TOURNAMENT_READS_PER_MINUTE` | 60 | Reads one player may make in a minute (0: no limit). |
| `IKEMEN_TOURNAMENT_POLLS_PER_MINUTE` | 90 | `ikemen_tournament_floor` polls one player may make in a minute (0: no limit). |
| `IKEMEN_TOURNAMENT_REQUESTS` | 64 | Sign-up requests a tournament keeps, 0 to 1024. |
| `IKEMEN_TOURNAMENT_SETUPS` | 64 | Approved setups a tournament takes, 1 to 256. |
| `IKEMEN_TOURNAMENT_PENDING_SETUPS` | 8 | Setups waiting for approval a tournament keeps besides, 1 to 64. When they are full, joins are refused until an organiser approves or removes one; an organiser's `add` still works. |
| `IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS` | 30 | A setup is online while it polled in the last this many seconds, 10 to 600. |
| `IKEMEN_TOURNAMENT_ONLINE_CALLS` | 64 | Online sets running at once on the server, over all its tournaments, 0 to 1024 (0: no online sets on this server). See phase 3. |
| `IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS` | 30 | A player is shown as present to the organisers while they polled in the last this many seconds, 10 to 600. |

Tournaments are system-owned objects in `ikemen_tournament` (the tournament), `ikemen_tournament_index` (a summary each, for the list, with the linked user IDs that `list {mine}` uses and never answers), `ikemen_tournament_owners` (each host's open and running tournaments, `{open, running, seq}`, and the server's; `seq` goes up on every write, so that two starts that read the same object cannot both be written; and under the keys `series:<user ID>` and `series:server` the series each account made and every series, `{ids, seq}`), `ikemen_tournament_venue` (a tournament's venue, see phase 2), `ikemen_tournament_series` (a series) and `ikemen_tournament_places` (a finished tournament's placement snapshot for its series; see phase 4). Players cannot write or read them through Nakama's storage API (see `ikemen_storage_guard.lua`); they read through the RPCs. A change reads the tournament (and its venue), changes it and writes it over the version it read, in one write, and starts again when another writer got in between.

### Examples

With a player's session: sign in (here with a device ID; `<server key>` is the server's `socket.server_key`, the `server_key` of the game's server profile), then call with the token.

```text
TOKEN=$(curl -s -u "<server key>:" "http://127.0.0.1:7350/v2/account/authenticate/device?create=true" \
  -d '{"id": "organiser-laptop-0001"}' | jq -r .token)
curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_create?unwrap" \
  -d '{"name": "Friday Cup", "game": "my_game", "format": "double",
       "options": {"best_of": 3, "separation": {"team_until": 8, "top_apart": 4}}}'
```

The answer's `id` names the tournament. Entrants from a CSV file, then check-in, the start, and a result:

```text
jq -Rs '{id: "<id>", import: {csv: .}}' entrants.csv | curl -s -H "Authorization: Bearer $TOKEN" \
  "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_update?unwrap" -d @-
curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_update?unwrap" \
  -d '{"id": "<id>", "checkin": "open"}'
curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_start?unwrap" -d '{"id": "<id>"}'
curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_report?unwrap" \
  -d '{"id": "<id>", "set": "W1-1", "winner": "a", "scores": [2, 1]}'
```

`entrants.csv`:

```text
name,tag,team,region,seed,points
Kai,KAI,Crew A,EU,1,
Juzu,,Crew B,NA,,1650
```

Server to server, with the runtime HTTP key (an organiser of every tournament):

```text
curl -s "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_list?http_key=<runtime.http_key>&unwrap" -d '{"state": "running"}'
curl -s "http://127.0.0.1:7350/v2/rpc/ikemen_tournament_export?http_key=<runtime.http_key>&unwrap" \
  -d '{"id": "<id>", "format": "csv"}' | jq -r .standings > standings.csv
```

### Running a tournament on a LAN

A venue without internet, or a community that wants its own events, runs its own server: IKEMEN Server Host ([hosting.md](hosting.md)), or `Ikemen_GO -server` on the organiser's PC (see [Optional dedicated-server launcher](#optional-dedicated-server-launcher)). Such a server is unofficial: its accounts and any ranking it keeps are its own and never count on the game's official servers. Players add it in the game's server picker, by its address and server key, or with a server profile file in `save/online_servers/` (the picker is being built; until it lands, a game reaches another server with `-nakama-config <file>`, see [Shipped client server profiles](#shipped-client-server-profiles)).

The organiser makes the tournament on that server, in the game (TOURNAMENTS, then NEW TOURNAMENT) or with the RPCs. Each PC the sets are played on opens the event and picks USE AS SETUP, which first asks for the setup's name (empty: the account's name; the name this PC joined with last is filled in) and joins it as a setup (`ikemen_tournament_setup {action: "join", name}`, with the device account it signs in with) and remembers it: a PC that is a setup of the event already is not asked the name again, and a setup PC started with a `-menu` path ending on `onlinetournaments` goes straight back to it. The organiser approves the setups in the TO menu (ORGANISER, then ATTENTION or SETUPS), matching the four-digit check code each shows, or sets NEW SETUPS to open (`setup_mode: "open"`) on a closed LAN. Once the bracket starts (START THE BRACKET), the server calls each ready set to a free setup, the setup's players confirm the result on their own controllers, and the setup reports it (see [phase 2](#tournaments-phase-2-setups-calls-and-the-venue-board)); the organiser runs the event from the TO menu (the organiser desk: `ikemen_tournament_floor` and `ikemen_tournament_call`), with an organiser account, or from a tool of their own with the runtime HTTP key. A PC on a screen everyone can see can show VENUE BOARD. An organiser making many changes from the game (entering a whole list by hand, say) can reach `IKEMEN_TOURNAMENT_PER_MINUTE` (30 changes a minute): on a LAN server, raise it, or use the HTTP key, which has no limit.

## Tournaments (phase 2): setups, calls and the venue board

Phase 2 runs an event at a venue. The PCs the sets are played on join the tournament as **setups**; the server keeps a **call queue** and calls each ready set to a free setup; the setup's two players play the set there in local versus, under the event's match rules, and confirm the result on their own controllers; the setup **reports** it, and the result counts at once (a dispute goes to the organisers). A **venue board** shows what is on the setups, what is up next and the latest results, and the **organiser desk** shows everything that needs the organiser. Players can **sign up** by themselves when the organiser allows it, and each stage of the event can have its own best-of.

Venue sets never use ranked play: no `ikemen_submit_result`, no ranked set and no claim queue; nothing is written outside the `ikemen_tournament*` collections. With no setup registered, a phase-1 event works as before. Online sets, played between the players' own games, are phase 3 (see [Tournaments (phase 3): online sets](#tournaments-phase-3-online-sets)).

### Roles

| Role | May |
|---|---|
| Organisers (the creator, the admins, the runtime HTTP key) | Everything of phase 1, `ikemen_tournament_call`, the organiser actions of `ikemen_tournament_setup`, `update {rules, requests}`, and the organiser desk (`floor` as `organiser`). |
| Setups (approved) | `floor` as `setup`, `ready` and `claim` for their own current call only, and `setup {action: "leave"}`. A setup cannot disqualify, record a no-show, override, undo, confirm, or touch another set. |
| Pending setups | Read their own setup view only. |
| Players | `join`, `leave` (their own sign-up, while open), check-in, `floor` as `player`, phase-1 claims, and `claim` for their own sets. |
| Any signed-in account | `list`, `get`, `floor` as `board`, `setup {action: "join"}` (pending until approved, unless the organiser picked `setup_mode: "open"`). |

A setup whose account is linked to an entrant is allowed, but it is never given that entrant's sets, and the organiser desk flags it (`is_player`). The organiser's own `call` of such a set to it is refused (`SETUP 3 is Ann's machine`), and a call whose setup becomes a player's of its set (an organiser links the account while the set waits or plays) ends with the reason `changed`.

### Best-of per stage and the event's match rules

`best_of` is the event's best-of; `pools_best_of` overrides it for the pools' sets, and `top_best_of` for the **top cut**: with `top_size` (4, 8, 16, 32 or 64) the bracket's top rounds are marked `top` when the bracket is built: in single elimination the rounds with at most `top_size / 2` sets, in double elimination the winners' and losers' rounds with at most `top_size / 4` sets, and always both grand finals. A bracket smaller than the cut is all top; byes and redraws never change the marks; pools and Swiss sets are never top. `top_best_of` without `top_size` is refused, and so is `pools_best_of` outside the `pools` format. Every set of the view and the export carries its `best_of` and `round_info`.

`round_info` is `{key, n}`: `pool` (n: the pool), `swiss` (n: the round), in single elimination `final`, `semis`, `quarters` or `round` (n), in double elimination `winners_final`, `winners_semis`, `winners_quarters` or `winners` (n), the same with `losers_`, and `grand_final` and `grand_final_reset`. Rounds count back from the last round of the set's side in its phase.

`rules` (in `create` and `update`) are the event's match rules, which setups play by: the lobby's match fields `rounds`, `time`, `life`, `game_speed`, `max_draw_games`, `auto_guard`, `guard_break`, `dizzy` and `red_life`, clamped to their ranges, and the set rules `switch_sides` and `winner_keeps_selection` (true or false; online sets play them, see phase 3). `best_of` is refused (it is an option), and so are unknown fields and values that are no value of their field. `rules: {}` clears them. They change in any state, and calls fetched later carry the new ones.

#### Default rules

On a server that sets `IKEMEN_RANKED_RULES` (see [Ranked rules](#ranked-rules)), a tournament is played by the server's ranked rules unless its organiser says otherwise. A `create` without `rules` gets the ranked rules of the tournament's `game` (its entry in `games`, else `default`; the built-in value under what an entry leaves out) as its `rules`: the match fields and the set rules `switch_sides` and `winner_keeps_selection`, as `rules` takes them. A `create` whose `options` have no `best_of` (or that has no `options`) gets the ranked `best_of` as `options.best_of`. The organiser's own choice always wins: `rules` given are kept as given (nothing is filled in beside them; `rules: {}` means none), and so is `best_of`. Both change later with `update` as ever; options are set whole there, so `update` with `options` without `best_of` leaves the event with no fixed score. A server with ranked rules of rounds 3, time 99 and best_of 3 creates every event with those unless the organiser picks others. `list` answers the defaults a `create` without a game gets (the create form sends none) as `default_rules` and `default_best_of`, and `get` those of the tournament's game, so a game can show them filled in; older games ignore them. A server without `IKEMEN_RANKED_RULES` (unset or blank) answers neither and fills nothing: an event without `rules` has none, and one without `best_of` no fixed score. A value that is not JSON counts as set: ranked sets then play the built-in rules, and new events get them too.

### Self sign-up

The `signup` option: `closed` (the default: organisers enter everyone), `request` (players ask, organisers answer) or `open` (players join at once).

- `ikemen_tournament_join {id, name, tag, team}`: while the tournament is open. In `open` mode the player becomes an entrant linked to their account (their own sign-up, which they may leave), with their tag and team as their profile's, and is checked in at once while check-in is open: `{result: "joined", you}`. In `request` mode, or when an entrant already has the name (a request never takes an entrant over), the player leaves a request (a second join updates it): `{result: "requested"}`. An account already linked answers `{result: "already", you}`. The name defaults to the account's display name, then its username. Refusals: 9 (started, or sign-up closed), 8 (the tournament or the request list is full), 3 (no name at all, or the HTTP key).
- `ikemen_tournament_leave {id}`: while open, a player leaves their own sign-up (`{result: "left"}`) or withdraws their request (`{result: "withdrawn"}`); an entrant an organiser entered stays (7: ask an organiser). A sign-up an organiser links to another account (an edit of its `user_id`, or a request's `link`) is the organiser's entry from then on.
- `update {requests: [{user_id, action, entrant}]}`, organisers, while open: `add` makes the requester an entrant, `link` links the entrant named (by default the one whose name the request collided with) to them, `refuse` drops the request. Only organisers see the requests (the view's `requests`, and the desk's attention list).

### Setups

A setup is an account (the PC's own device account) joined to one tournament: `{id ("s1", "s2", ...), number (1-999; 0 while pending), name (at most 24 characters), state ("pending" or "ready"), stream, paused}`, at most one per account, `IKEMEN_TOURNAMENT_SETUPS` approved ones per tournament and `IKEMEN_TOURNAMENT_PENDING_SETUPS` waiting for approval (a cap of their own, so that accounts joining and never approved cannot leave the approved setups without room). A setup shows a four-digit **check code** (from its account and the tournament; never stored) that the organiser's setup list shows too, so the organiser can match machines before approving them. `setup_mode: "open"` approves joins at once: for closed LANs only. One setup can be the **stream setup**.

A setup's poll (`floor` as `setup`), `ready` and `claim` are its presence: it is online while it polled in the last `IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS`. Presence is kept in the Nakama node's local cache, so it assumes **one Nakama node**, as ikemen-host, the server kit and the HDBZ servers run.

### The call queue

A set can be called when it is ready with a generation, both players are known, it is not called, held for its generation, disputed or claimed, and neither player is in a call. The queue's order: the **wave** (in a bracket, one more than the latest set that feeds it, so bracket order; in pools and Swiss, the round), then the sets **holding up the bracket** (whose winner or loser has an opponent already waiting), then the **oldest ready** (the generation), then the order of the sets.

While the tournament runs with `auto_call` on, every change (a result, a start, an undo, a setup's poll that finds a free setup and a set to call) calls the queue's sets to the free setups (approved, not paused, online, without a call), lowest number first. A player's own setup never gets their set. Marked sets wait for the stream setup when there is one (a marked set of the stream setup's own player goes to the other setups instead); it takes the next unmarked set when no marked set waits (`stream_takes: "any"`) or idles (`"marked"`). Pools have many ready sets per player: a player is called to one at a time. The organiser can also call a set by hand (holds and the order do not matter, and the setup may be offline or paused), take a call back (`uncall`, which holds the set for its generation unless `hold: false`), hold a set, or mark it for the stream.

Every call is bound to the set's **generation** (`gen`): a set gets a new one each time it becomes ready, and loses it when it goes back to pending (an undo, a redraw, a slot change). A call ends when its set gets a result, is disputed, leaves ready or gets a new generation, or its setup goes; the setup's `ended` says why (`recorded`: it reported it; `organiser`: another recorded it, a disqualification or no-show included; `disputed`; `uncalled`; `removed`; `changed`), once. A late report can never land on a new pairing.

The no-show timer (`noshow_seconds`, 600 by default; 0: none; 60 to 3600) only shows the organiser a called set whose players are not both there in time (`late`); nothing happens by itself: the organiser records a no-show, disqualifies, or restarts the timer.

### Reports and disputes

The setup's players confirm the result on their own controllers; the setup then sends `claim {set, gen, winner, scores}` (or `disputed: true`, which needs a winner too, so that a set the players stop can go to the organisers with its score). A setup's report counts at once (`by: "setup"`), and every report and dispute is logged in the server's log; organisers can always undo or override it. A dispute frees the setup and keeps the set out of the queue until an organiser reports it (`report`, as in phase 1).

`claim` is idempotent. The rows are checked in order; the first that applies answers:

| # | Situation | Answer (success unless noted) | Writes |
|---|---|---|---|
| 1 | No such set | `{result: "superseded", reason: "changed"}` | none |
| 2 | The set is done for this `gen`, with the same winner (and the same scores, when given) | `{result: "recorded", already: true}` | none |
| 3 | The set is done for this `gen`, with another result | `{result: "superseded", reason: "recorded", winner, scores}` | none |
| 4 | The set is disputed for this `gen` by the calling setup | `{result: "disputed", already: true}` | none |
| 5 | The set has another `gen`, or is not ready | `{result: "superseded", reason: "changed"}` | none |
| 6 | The tournament is not running | 9 | none |
| 7 | The caller is the approved setup holding the call of (set, gen) | `{result: "recorded"}` (a score the set's best-of refuses: 3), or `{result: "disputed"}` | the tournament (and the venue) |
| 8 | The caller is a setup without that call | `{result: "superseded", reason: "uncalled"}` | none |
| 9 | The caller is linked to one of the set's players | as phase 1's claims: `recorded`, `waiting` or `disputed`; the same claim again `{result: "waiting", already: true}` (`"disputed"` once the other claim disagrees); `disputed: true` refused (3), except from a player of an online call of this `gen` (phase 3) | the tournament |
| 10 | Anyone else | 7 | none |

Every answer carries `{set, gen}` and no view. `superseded` is a final answer, not an error: the call or set is over. A setup's game keeps a report until it gets an answer: it drops it on any success and on codes 3, 5, 7 and 9, and sends it again on 8, 10, other codes or no answer.

### RPCs

| RPC | Payload | Answer | Who |
|---|---|---|---|
| `ikemen_tournament_floor` | `{id, as, since}` | the floor view of `as`, or `{unchanged, since}` | Anyone signed in, the HTTP key |
| `ikemen_tournament_setup` | `{id, action, setup, name, number, stream, paused, user_id}` | the setup's floor (`join`), `{left}` (`leave`), the organiser's floor | Any account (`join`), the setup (`leave`), organisers |
| `ikemen_tournament_call` | `{id, action, set, setup, on, absent, hold, settings, online, conflict}` | the organiser's floor | Organisers |
| `ikemen_tournament_ready` | `{id, set, gen, a_here, b_here, playing, score}`; a player: `{id, set, gen, here, test_ai, failed, session, score}` (phase 3) | `{result: "ok", call}` or `{result: "superseded", reason}` | The setup holding the call; a player of an online call |
| `ikemen_tournament_claim` | `{id, set, gen, winner, scores, disputed}` | see the table above | Setups, the set's players |
| `ikemen_tournament_join` | `{id, name, tag, team}` | `{result, you}` | Any account (not the HTTP key) |
| `ikemen_tournament_leave` | `{id}` | `{result}` | The player |

Unknown payload fields are refused (3). The errors are phase 1's: 3, 5, 7, 8 (a cap, or too many requests), 9 and 10.

**floor:** `as` is `organiser` (organisers only), `setup` (the caller's setup), `player` or `board`; by default organiser for organisers, else setup for a setup, else player for a linked player or one with a request, else board. Every answer has `{id, since, name, state, phase, as}`. `since` is a token of the stored versions (an organiser's also changes every 10 seconds, for the online flags and timers): sent back while nothing changed, it answers `{unchanged: true, since}`. A setup's or organiser's poll calls the next sets when a free online setup and a set to call wait; polls that find nothing to call never write. Times are seconds elapsed (`waited`), never timestamps, and no answer carries user IDs but the organiser's (its setups, and the sign-up requests it answers by user ID).

- `setup`: `setup {id, number, name, state, stream, paused, check}`; `call {set, gen, round, phase, best_of (3 with best_of_default when the event has none), a {id, name, tag, team}, b, rules, state, a_here, b_here, waited, noshow_seconds, stream}` or none; `ended {set, gen, reason}` or none.
- `player`: `you {entrant, name, tag, checked_in, dropped, eliminated, place, self}` (or `{requested: true}`, or none); `call {set, gen, round, opponent {name, tag}, setup {number, name}, state, waited}`; `next {set, round, opponent, status (pending, ready or disputed), ahead (its place in the queue, from 0)}`; `last {set, won, side, scores, by}`; `signup {open, mode}`; `checkin {open}`.
- `board`: `on_setups [{number, name, stream, set, round, a {name, tag}, b, state, waited}]`, `up_next` (the queue's first 12: `{set, round, a, b, marked}`), `recent` (the last 8 results of called sets, newest first), and `standings` (the top 8 `{place, name, tag}`) in pools or Swiss, or once finished.
- `organiser`: `settings`; `counts {entrants, checked_in, ready, called, playing, done, sets, requests, pending_setups}`; `attention` (`disputed {set, round, a, b, by, claims, dispute}`, `claimed {set, round, a, b, claims}` for a set not called with one player's claim (out of the queue until the other claims too), `late {set, setup, missing, waited}`, `offline {set, setup}` for a setup with a call not yet playing that stopped polling (a game cannot poll during a set), `request {user_id, name, tag, team, entrant, waited}`, `setup {setup, check, waited}` for a pending setup); `setups [{id, number, name, state, stream, paused, online, check, is_player, user_id, call}]`; `queue` (the first 30, held sets included: `{set, gen, round, a, b, wave, holding, held, marked}`); `calls [{set, gen, round, a, b, setup, state, a_here, b_here, waited, late, by}]`.

**setup** actions: `join` (any signed-in account but the HTTP key; not once the tournament is finished; an optional `name`, at most 24 characters, by default the account's name, and an empty one shows as `SETUP <number>` once approved; a repeat answers the same setup and ignores `name`; organisers get notification 4114, at most once an hour per account), `leave` (the setup: it is removed and its call ends), `approve` (`setup`, with an optional `number`, by default the next free one, and `name`, by default the name the setup joined with, or `SETUP <number>` when that is empty; an empty `name` gives `SETUP <number>`), `edit` (`number`, `name`, `stream`: one stream setup, setting it moves the flag; `paused`), `remove`, and `add` (a ready setup for `user_id`, for LAN scripts; the HTTP key may use it).

**call** actions: `call {set, setup}`, `uncall {set, hold}`, `hold {set, on}` (a ready set), `mark {set, on}` (a set that is not over), `restart_timer {set}`, `no_show {set, absent: "a" or "b"}` (records the other player's win as a no-show, with or without a call), `settings {settings: {auto_call, noshow_seconds, setup_mode, stream_takes}}` and `run` (call the next sets now, even with `auto_call` off).

**ready:** while the call is `called`, `a_here` and `b_here` mark the players there (or not); `playing: true`, once both are there, starts the set (`state: "playing"`).

### Notifications

Sent once a change is written, never persistent, with IDs and names only. They are only nudges ("poll now"): a game cannot list the ones it missed, so the floor is the truth.

| Code | Subject | To | Content |
|---|---|---|---|
| 4110 | `ikemen_tournament_call` | The setup's account | `{id, set, gen}` |
| 4111 | `ikemen_tournament_called` | The set's linked players | `{id, set, setup {number, name}, opponent}` |
| 4112 | `ikemen_tournament_ended` | The setup's account, when its call ended | `{id, set, gen, reason}` |
| 4113 | `ikemen_tournament_disputed` | The organisers (the creator and the admins) | `{id, set}` |
| 4114 | `ikemen_tournament_setup` | The organisers | `{id, setup, check}` |

4115 to 4118 are online sets' (see [phase 3](#notifications-4115-4119)); 4119 is kept for the bracket sites.

### Venue settings and storage

The venue's own settings (`call {action: "settings"}`): `auto_call` (true), `noshow_seconds` (600), `setup_mode` (`approve`, or `open` for closed LANs only) and `stream_takes` (`any` or `marked`). The server's settings are in [Tournament settings](#tournament-settings): `IKEMEN_TOURNAMENT_SETUPS`, `IKEMEN_TOURNAMENT_PENDING_SETUPS`, `IKEMEN_TOURNAMENT_REQUESTS`, `IKEMEN_TOURNAMENT_POLLS_PER_MINUTE` and `IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS`. A game polls the floor every few seconds (a setup or the board every 5, the organiser desk every 3, the event screen every 10), within the 90 polls a minute; `IKEMEN_TOURNAMENT=off` turns every tournament RPC off, these included.

The venue is one system-owned object, `ikemen_tournament_venue/<tournament id>`, made by the first setup join or organiser call: the setups, the calls, holds, stream marks, why each setup's last call ended and the last 16 results of called sets. Every change of the tournament rewrites the venue in the same storage write, after reconciling it with the tournament, so a change of the venue alone made against a tournament that changed meanwhile starts again; `delete` removes it too.

### The game's tournament screens

The title menu item `onlinetournaments` (TOURNAMENTS; a screenpack adds it, the default menus do not have it) opens `external/script/tournament.lua` (after the server picker, when the build has one and the screenpack turns it on: `online.f_pickServer('tournaments', itemname)`), which calls the RPCs above through `nakama.rpc(id, payload[, tag])`, a script call for `ikemen_tournament_*` RPCs only, whose answer arrives as an `rpc` event (`{id, tag, code, answer}`, see [Lua API](#lua-api)). Its screens: the list of the server's tournaments (and NEW TOURNAMENT); an event (sign up, leave, check in, sets, standings, rules, and the player's next set from `floor` as `player`); setup mode (`setup {action: "join", name}`, the name asked first unless this machine is a setup of the event already, `floor` as `setup`, `ready` and `claim`); the venue board (`floor` as `board`); and the TO menu (`floor` as `organiser`, `call`, `setup`, `update`, `report`, `checkin`, `dq`, `start`, `redraw`). The screens poll at the intervals above and at once when a tournament notification arrives; vertical menus only, with one extra key, so a game whose menus have no left or right (Hyper DBZ's, for example) can run an event. On a server with phase 4 (its `list` and `get` answers carry `features`), the list also sorts open events by start time and filters UPCOMING (`list {upcoming}`), the start times show in the player's own zone (`nakama.localOffset`) counted from the answers' `now`, NEW TOURNAMENT and the TO menu's SCHEDULE and SERIES set a start time, a check-in window and a series (`create` and `update` with `starts_at`, `checkin_minutes` and `series`; `series_list {mine}` and `series_save` for NEW SERIES), the creator can DELETE the event (`delete`, asked twice), SERIES under NEW TOURNAMENT opens the list of series (`series_list`, all or `mine`) and a series (`series_get` polled with `since` every 10 seconds: its standings, or its events, which open the event screen; the event screen's SERIES opens the event's series), whose organisers get ORGANISER (`series_save {id, name, points_table, count_best}` for RENAME, POINTS and COUNT BEST, `series_save {remove}` for REMOVE EVENT, the tournament's own `update {id, series}` for ADD EVENT (picked from `list {organiser}`), and `series_delete` for DELETE SERIES, asked twice), and a START refused because the host runs another tournament shows `message.tournamentrunning` (`message.tournamenthostrunning` to an admin who is not the host). NEW TOURNAMENT starts on the list's `default_rules` and `default_best_of` when the server answers them. Without `features` every one of these is hidden and the payloads are those of before.

A setup plays each set as local versus under the event's `rules`, applied for the set only (`applyLocalMatchRules(rules)`, and `applyLocalMatchRules(nil)` on every way out of the set, errors included; they never reach `config.ini`): draws and quit games are played again, and leaving the character select screen pauses the set with its score. Its reports wait in `save/tournament_pending.json`, per server, until the server answers them: any success answer (`recorded`, `disputed`, `waiting`, `superseded`) or a refusal with code 3, 5, 7 or 9 ends a report; anything else is sent again after 5 s, 15 s, then every 60 s, for 24 hours. The screens' keys are in [lobby-screenpack.md, Tournaments](lobby-screenpack.md#tournaments).

When the event's `rules` have `switch_sides` or `winner_keeps_selection`, a setup begins a local tournament set (`nakama.beginSet{kind = "tournament", local = true}`), and `start.lua` switches sides and keeps the winner's pick as in a ranked set. The score, the result screen and the report stay by controller, so the report is the same as without the side rules. After a pause the games so far are counted again, so the sides are where they were; the winner's kept pick does not carry over a pause. After each game that counts, a setup sends the live score (`ready {score}`).

**Online sets** (phase 3). While the player has an online call, the event screen polls `floor` every 3 seconds and shows the call: confirm says READY (`ready {here}`, with the test AI level when the game runs with `-netplay-ai` and the event allows test AI; such a game says READY by itself). Once the call has a session, the game joins it at once: `joinMatch(session)`, `setPairing(peer, host, levels)`, `beginSet`, the P2P session, then versus through the ranked flow (`start.f_selectMode`), which counts the games, switches sides, keeps the winner's pick and claims the decided set (`submitRankedSet`, queued in `save/tournament_claims.json`). After each counted game the game sends the live score (`ready {score, session}`, a then b). A session that does not open sends `ready {failed, session}` and shows CANNOT CONNECT. When the set is still undecided after at least one game and the netplay session with the other game broke (its menus no longer run in step, and the engine has a session warning: the other player was lost in a fight, or the next game could not synchronize with them), this game forfeits the other player and claims the set (no scores), then shows the screen after the set alone. Leaving by this player ends the session without a warning (Esc) or in both games at once (leaving select), so it never claims; before any game nothing is claimed, and the call goes back to called when the session's match is gone. After the set, a screen waits up to 10 seconds for the answer to the claim (both games leave it on the same frame, as after a ranked set) and shows RECORDED, WAITING FOR YOUR OPPONENT, DISPUTED, the server's other result, or SAVED, WILL SEND. When the opponent's claim waits for this player, the event screen shows it with CONFIRM (the same claim) and REPORT A PROBLEM (`claim {disputed: true}`). At a tournament set's end, ik_rematch offers only Exit.

## Tournaments (phase 3): online sets

Phase 3 plays a tournament's sets online: the venue **calls** a ready set to its two players' own games, both players press **READY**, the server makes an `ikemen_session` match in mode `tournament` for the two of them, and both games play the set through the ranked flow and **claim** the result. Agreeing claims record it; disagreeing claims go to the organisers. Ratings are never written: nothing leaves the `ikemen_tournament*` collections, and `ikemen_submit_result`, `ikemen_ranked*` and `ikemen_rating*` are never touched. With `online_calls: "off"` (the default) phase 2 works as before.

### Online calls

The venue setting `online_calls` (`call {action: "settings"}`, or `create {venue: {online_calls, host}}` so an online event has its venue from the start):

- `off` (the default): setups only.
- `all`: every call is online; setups are not used.
- `overflow`: setups first; the sets left are called online. Marked sets still wait for the stream setup.

A set is called online only when both its players are linked to accounts; a ready set with an unlinked player is an `unlinked` row on the desk. A player is in one call at a time, and the server runs at most `IKEMEN_TOURNAMENT_ONLINE_CALLS` online sets at once, counted over all its tournaments (each venue's count is kept in the node's local cache, as presence; two events calling sets in the same moment may pass it by a few). A set the cap holds back is called at the tournament's next change, or the organiser desk's next poll, once there is room. Online calls do not wait for presence: a set is called when it is ready, and the no-show timer handles absence (waiting for presence would let a player stall the bracket by staying away). An organiser can also call a set online by hand: `call {action: "call", set, online: true}`.

An online call freezes, at the call, the event's match rules, the set's best-of, the side rules (`switch_sides`, `winner_keeps_selection` from `rules`) and the host (`host`: `a`, the top slot, by default, or `b`). Both games read the same frozen rules; the guest checks the host applied them. A change by the organiser after the call does not reach a running set.

### Ready and the session

`ikemen_tournament_ready {id, set, gen, here, test_ai, failed, session, score}` from a linked player of the online call of (set, gen):

- `here` (true or false): the player is ready (or not), while the call is `called`.
- `test_ai` (a level, 0 to 8): the test AI level the player's game will use. Accepted only when the tournament's `test_ai` option is on and the server allows the account (`IKEMEN_TEST_AI`, see [Test AI (online tests)](#test-ai-online-tests)); otherwise 7. The server writes the level into the call with each READY; a READY without it clears it.
- `failed` (`p2p`, `p2p_old`, `session_failed` or `cancel`) with `session` (the ID of the session that did not come up; each needs the other): the session did not come up. A report about another session than the call's current one changes nothing (a late report of an earlier attempt). While the set plays and nobody has claimed, the call goes back to `called` (both not ready, no session, one more attempt) once both players reported it, or at once when the session's match is gone. One player's report alone, with the match still running, only waits for the other's: one player cannot end a session the other is playing in. After 3 attempts the desk shows `noconnect`.
- `score` (`[a's games, b's games]`): the live score, shown on the board and the desk. A setup may send it too. A player's game sends it with `session`, the ID of the session the score is from (a `session` with neither `failed` nor `score` is refused, 3).

A player with no matching call gets `{result: "superseded", reason}`; a setup's fields from a player, and a player's from a setup, are refused (3). When both players are ready, the server makes one `ikemen_session` match (mode `tournament`, both players expected, the host first, the frozen rules as `ranked_rules`, the set rules as `ranked_best_of`, `ranked_switch_sides` and `ranked_winner_keeps_selection`, `test_ai` when either player has a level) outside the write, then stores its ID in the call (`state: "playing"`) only if the call still waits for one, and tells both players (4115). A match made by a request that lost the race ends by itself after 60 seconds empty. The answer is `{result: "ok", call}`, the player's view of the call.

The session tells the venue when a game was played (the first valid rematch choice while both players are in the session) and when a player left the other before the set was decided. A note counts only for the call's own generation and session. Between the games of a set the games go straight back to character select, with no rematch choice, so a game also counts as played once both players' games sent a `score` of at least one game with the call's current session: one game's score alone, or a score from an earlier session, is not enough. When the call goes back to `called` (a failed or lost session, or `reset_session`), it forgets that a game was played: the next session plays the set from its start.

### Claims

`ikemen_tournament_claim` from a player of an online call works as row 9 of the phase-2 table, with three additions:

- `disputed: true` from a player of the online call of this `gen` (REPORT A PROBLEM) marks the set disputed by that player (`dispute.by: "player"`, with the entrant) and answers `{result: "disputed"}`; the same again answers `{result: "disputed", already: true}`.
- Claims keep their time. One claim waiting tells the other player (4116) with `confirm_in`, the seconds until it counts by itself, when it will.
- A player's claim of the other winner on a set the server recorded from one claim (`by: "auto"`) answers `superseded` as before and is also kept as a **conflict** for the organisers (once per player; 4113 with `conflict: true`). A REPORT A PROBLEM that comes after the result counts the same way (the desk's row has `disputed: true`). The desk shows it until an organiser dismisses it (`call {action: "dismiss", conflict: <set>}`) or the result changes.

Disagreeing claims mark the set disputed by the players (`dispute.by: "players"`, bound to the generation), so the call ends with the reason `disputed`. Every result and dispute of an online set tells both players (4117).

### No-shows and automatic results

The server's timers run on the next write or poll of the tournament (any `floor` poll writes when one is due):

| Situation | `auto_no_show` off (the default) | on |
|---|---|---|
| Neither player ready after `noshow_seconds` | `late` on the desk | `late` on the desk (never automatic) |
| One ready, one not | `late` on the desk, 4118 once to the absent player | a no-show for the absent player (`by: "auto"`), 4118 with `auto: true` |
| Both ready, session made, nobody joins | after 60 seconds the match ends; the call goes back to `called` | same |
| One claim, a game was played | it counts after `confirm_seconds` (`by: "auto"`) | same |
| One claim, no game played | `claimed` on the desk; the organiser decides | same |
| Claims disagree | disputed; the organiser decides | same |

The timer of an online call counts from the call, and starts again when the call goes back to `called`; `restart_timer` restarts it. Every result the server makes says `by: "auto"`; the organiser can undo or override it like any result. The session's match ending after a game with no claim is a `noresult` row on the desk.

### Options

New tournament options (with the others; they change only before the start):

| Option | Values | Default | Meaning |
|---|---|---|---|
| `gf_best_of` | odd 1 to 99 | none | The grand finals' best-of (GF1, GF2); wins over `top_best_of`. Refused for Swiss. |
| `hide_opponents` | true or false | as `redraw` | Players do not see a redraw group's sets' players until the set is called or done. `get`, `floor` and `export` keep the draw hidden; organisers see it. |
| `test_ai` | true or false | false | Test AI may play this event's online sets (only for accounts the server allows). |
| `confirm_seconds` | 0, or 30 to 3600 | 180 | How long one claim waits before it counts (0: never by itself). |
| `auto_no_show` | true or false | false | See the table above. |

With the draw hidden, `get`'s `since` follows the venue too (a call shows a set), and `export` is refused to players (7, "The organiser keeps the draw hidden") while the event runs.

### Organiser actions and views

`call` gains `call {set, online: true}`, `reset_session {set}` (an online call back to `called`; its failed attempts are forgotten), `dismiss {conflict}`, and the settings `online_calls` and `host`. `no_show`, `uncall`, `restart_timer`, `hold` and `mark` work on online calls. An online call's ended reason is kept an hour under `"o:<set>"`.

- `player`: an online call adds `{online, side ("a" or "b"), host (whether this player hosts), peer, here {mine, theirs}, session, best_of, rules, sides {switch, keep}, test_ai, attempts, games, late, noshow_seconds}`; `claim {mine, theirs, confirm_in}` (each `{winner: "a" or "b", scores}`) while the set has a claim. `peer` is the opponent's user ID, the one user ID a player gets: their game needs it to pair, and only the two players get it, only while the call lasts. A hidden opponent shows as `next {hidden: true}` with no opponent.
- `board`: online rows in `on_setups` have `setup {online: true}`; every row has `games` when there is a live score. `up_next` hides hidden draws (`hidden: true`).
- `organiser`: online rows in `calls` have `online`, `here {a, b}`, `present {a, b}` (who polled lately, `IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS`), `attempts`, `played`, `left {a, b}`, `session` and `games`. Attention adds `claimed` (with `online` and `confirm_in` for an online call), `noconnect`, `noresult`, `conflict {set, gen, entrant, winner, scores, result, waited}` and `unlinked {set, missing}`.

### Notifications 4115-4119

As phase 2's: nudges only, never persistent, IDs and small fields, never a user ID.

| Code | Subject | To | Content |
|---|---|---|---|
| 4115 | `ikemen_tournament_session` | Both players | `{id, set, gen}`: the session is made, join now |
| 4116 | `ikemen_tournament_claimed` | The player who has not claimed | `{id, set, gen, confirm_in}` |
| 4117 | `ikemen_tournament_result` | Both players of an online set | `{id, set, result ("recorded" or "disputed"), by}` |
| 4118 | `ikemen_tournament_late` | The absent player, once when late, and on an automatic no-show | `{id, set, gen, auto}` |
| 4119 | `ikemen_tournament_site` | The organisers | kept for the bracket sites' sync |

4111 (`ikemen_tournament_called`) carries `online: true` and no setup for an online call.

### Settings

| Setting | Default | What it does |
|---|---|---|
| `IKEMEN_TOURNAMENT_ONLINE_CALLS` | 64 | Online sets running at once on the server, over all its tournaments, 0 to 1024 (0: no online sets on this server). |
| `IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS` | 30 | A player is present while they polled (`floor` as `player`, `ready`, `claim`) in the last this many seconds, 10 to 600. Kept in the node's local cache, as setups' presence. |

### Security

| Threat | Answer |
|---|---|
| A player claims a win they did not get | The other game claims too; disagreement is a dispute for the organisers. |
| A player blocks their own game's claim | Their claim is missing; the honest claim waits `confirm_seconds` and counts only if a game was played. |
| An honest game cannot claim in time (a crash, a power cut) and a false single claim counts | The game sends its claim again for 24 hours; when it arrives it is a conflict on the desk, and the organisers get 4113. |
| A player joins someone else's session | The session takes only its two expected players. |
| A player turns test AI on alone | The server writes the levels at `ready`, only when the tournament and the server allow it; the games' handshake checks them. `test_ai` is off by default. |
| A player reads the hidden draw | `get`, `floor` and `export` filter it. |
| Session spam | Sessions are made only for a live online call with both players ready, one per call, within the online call cap. |
| Rating writes | Tests check that every phase-3 path writes only `ikemen_tournament*`. |

## Tournaments (phase 4): schedules and series

Phase 4 lets a host plan events ahead: a tournament may have a start time and a check-in window before it, and tournaments can be linked into a **series** with standings over its events (see [Series](#series)). The host's rule of phase 1 still holds: one running tournament per host (`IKEMEN_TOURNAMENT_RUNNING`), and as many open ones, scheduled or not, as `IKEMEN_TOURNAMENT_PER_ORGANISER` allows (10). The server writes no rating and no ranked record for any of it.

### Start times

A **scheduled** tournament is an open one with a start time, `starts_at`: whole seconds since 1970, UTC. There is no new state: a scheduled tournament's `state` is `open`, as every tournament's before its start, so a game that knows nothing of start times lists and runs it as ever. **Nothing starts by itself** at the start time: an organiser presses START (`ikemen_tournament_start`), early or late, as for any tournament, and the running rule and the 2 entrants apply then. Once the start time has passed and the tournament is still open it is **due**; it is still scheduled, not running.

`create` and `update` take:

- `starts_at`: the start time, from a minute ago to `IKEMEN_TOURNAMENT_SCHEDULE_DAYS` days ahead (90), or refused (3) with `starts_at must be within the next N days` (a time more than a minute back: `starts_at is in the past: it must be within the next N days`). The start time a tournament has already may be sent back as it is, even once it has passed. `0` or `false` takes the start time off, and its check-in window with it; JSON `null` (or leaving it out) changes nothing.
- `starts_in`: for tools, seconds from the server's own clock; the server stores that time rounded to the minute. `0` or `false` takes the start time off. Not with `starts_at`.
- `checkin_minutes`: the check-in window, 0 (none, the default) to 240 minutes before the start time. A window needs a start time (`checkin_minutes needs a start time`).

They change only while the tournament is open; after the start they are refused (9) with `the start time can change only before the tournament starts`. They never change the tournament's `options`.

Every view (`get`, and the answers of `create`, `update` and the other changes) carries `starts_at`, `checkin_minutes` (0 without a window), `starts_in` (seconds to the start time from the server's clock, negative once it has passed; only with a start time), `now` (the server's time), `can_delete` (true for the creator and the HTTP key, who may `delete` the tournament) and `features`. A game counts down from `starts_in` and shows times from `now`, so a wrong clock on the player's device changes nothing.

`features` is `{schedule: true, series: true, running, schedule_days}`: `running` is `IKEMEN_TOURNAMENT_RUNNING` (0: no limit) and `schedule_days` is `IKEMEN_TOURNAMENT_SCHEDULE_DAYS`. A game shows its start time, check-in window, series and delete items only when `features` is there (and series items only with `features.series`): an older server's `create` drops the new fields without a word, and its `update` refuses them.

### The check-in window

With `checkin_minutes`, check-in opens by itself that many minutes before the start time, as if an organiser had sent `checkin: "open"`: players check in, and the start leaves out whoever has not. Nakama has no timers, so the window is lazy:

- From when it is due, every read shows check-in open (`checkin.open` and `checkin.used` true in the view, `checkin` true in the list's row) with no write. `get`'s `since` gets `/w` at its end, so a game polling with `since` sees the change once.
- The tournament's next write opens it for real, before the change is made: a player's `checkin` or `join`, an organiser's change or `start`, or any `floor` poll (the organiser desk, a setup, a player or the board), which writes it as it runs the server's timers. A game from before phase 4 therefore sees check-in open and checks in as ever.
- It opens once per start time (the tournament keeps `checkin.auto_at`, the start time it opened for): an organiser's `checkin: "close"` or `"off"` afterwards stands. A new start time arms the window again. An `update` that moves or takes off the start time (or changes `checkin_minutes`) while a window is due but not yet written leaves check-in as it was, so a postpone arms the window for the new time and taking the start time off does not leave check-in open (and used, which would make the start leave out everyone who had not checked in); a `checkin` in the same call still applies.

An organiser can still open, close or turn off check-in by hand at any time before the start, with or without a window.

### The list

`ikemen_tournament_list` rows carry `starts_at`, `starts_in`, `checkin` (check-in open, by hand or by a window that is due), and for a tournament of a series `series` and `series_name` (none when the series is gone). `upcoming: true` keeps only the open and running tournaments (with `state`, both must hold), and `series: "<id>"` only the tournaments of one series; an older server ignores both. The answer carries `features` and `now`. Index rows written before phase 4 list as unscheduled, and in no series, until the tournament's next write.

The list's index row (`ikemen_tournament_index`) keeps `starts_at`, `checkin_minutes`, `checkin_open`, `checkin_auto_at` and `series`, so the list shows a window and a series without reading the tournaments. The export (`format: "json"`) carries `starts_at` and `series`; its `format_version` stays 1.

### Series

A **series** is a named, ordered list of up to 64 tournaments, with standings that add up placement points over its finished events: a monthly league, a circuit of weeklies. Series points are not a rating: nothing writes a rating or a ranked record, and communities keep their own rankings from the exports as ever.

A series is `{id, name (1 to 32 characters), creator, admins (at most 16 user IDs), created, updated, events (tournament IDs, in the order they joined), points_table, count_best}`. Its **organisers** are its creator, its admins and the HTTP key; only the creator (or the HTTP key) changes the admins or deletes it. It has no state of its own and nothing in it starts by itself.

| RPC | Payload | Answer | Who |
|---|---|---|---|
| `ikemen_tournament_series_save` | `{id, name, admins, points_table, count_best, remove}` | the series, as `series_get` | Without `id`: anyone who may create tournaments (in `list` mode, the listed organisers). With `id`: the series' organisers |
| `ikemen_tournament_series_delete` | `{id}` | `{deleted}` | The creator (or the HTTP key) |
| `ikemen_tournament_series_get` | `{id, since}` | `{id, name, organiser, can_delete, admins, created, updated, points_table, count_best, events, standings, features, now, since}`, or `{unchanged, since}` | Anyone |
| `ikemen_tournament_series_list` | `{mine, limit, cursor}` | `{series, cursor, features, now}` | Anyone |

**series_save** without `id` creates a series (`name` needed); with `id` it changes the fields given. Unknown fields are refused. `points_table` is 1 to 32 rows `{place, points}`, starting at place 1, the places going up row by row (whole numbers, at most 1024), the points whole numbers from 0 to 10000; it defaults to the table below. `count_best` is 0 (every event counts, the default) or 1 to 64 (only each player's best that many event scores count). `remove` (with `id`; at most 8 tournament IDs) takes tournaments off the series, each in a write of its own with the series (a tournament that is gone only leaves the list). Creating counts against `IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER` (the creator's series; the HTTP key has no limit) and `IKEMEN_TOURNAMENT_SERIES_MAX`, refused (8) with `You have N series, the most this server allows` or `This server has N series, the most it allows`.

**series_get:** `admins` only for its organisers. `events` lists the linked tournaments in the series' order, `{id, name, state, starts_at, starts_in, started, finished, entrants, winner}` (`winner`: the name of the one player placed first, once the tournament is finished); a tournament that is gone is left out. `standings` are below. `since` is the series' version and a hash of its tournaments' index rows, so any change of the series or of one of its tournaments (a finish, an undo, a rename) moves it; `get {since}` answers `{unchanged: true, since}` while it is the same.

**series_list:** `limit` 1 to 100 (20 by default), `cursor` as `ikemen_tournament_list`'s; `mine: true` keeps the series the caller organises. Each entry: `{id, name, events (how many), organiser, updated}`.

**series_delete:** the series goes; then, best effort, its tournaments (at most 64) leave it. A tournament that still names a series that is gone is harmless: its view and list row have no `series_name`, and `update {id, series: ""}` clears it.

#### Linking a tournament

A tournament joins or leaves a series only from its own side, so nobody can pull someone else's events into their series:

- `create {series: "<id>"}` or `update {id, series: "<id>"}` joins it: the caller must organise both the tournament and the series. The series must exist (`No such series`, 5) and have room (`This series has 64 events, the most it takes`, 8). The tournament goes at the end of the series' events; joining the series it is in already changes nothing. A tournament in another series leaves that one in the same write.
- `update {id, series: ""}` leaves the series: organising either side is enough. An update of only `{id, series: ""}` may come from an organiser of the series who does not organise the tournament; with any other field the caller must organise the tournament.

A tournament joins or leaves a series in any state. The tournament and the series records it changes are written together, each over the version read, so two tournaments joining one series at once never lose one. A finished tournament joining a series gets its placement snapshot then.

#### Placements and points

When a tournament of a series is written finished (as it finishes, when it joins finished, or when a result of its final is corrected), its **placement snapshot** is written in the same write, in `ikemen_tournament_places`: who placed where (the standings' placements, players knocked out together sharing one), at most 256 rows, for placements 1 to 256. A player is counted by the account the entrant is linked to, otherwise by the name without regard to case (a player entered by name in one event and linked in another counts as two). A finish never writes the series record, so finishes of a series' events never get in each other's way. An `undo` that takes a finished tournament back to running leaves its snapshot, but the standings count only finished tournaments, so it drops out of them until it finishes again. Deleting a tournament deletes its snapshot and takes it off its series.

A placement scores the points of the last row of `points_table` whose place is at or above it, so players who share a placement share the points. The default table:

| Place | 1 | 2 | 3 | 4 | 5 | 7 | 9 | 13 | 17 | 25 | 33 | 49 | 65 | 97 |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Points | 100 | 75 | 60 | 50 | 40 | 32 | 24 | 18 | 12 | 8 | 5 | 3 | 2 | 1 |

Everyone placed down to 256th scores at least 1 point.

#### Standings

`series_get`'s `standings` are worked out from the snapshots on every read, and never stored, so a new `points_table` or `count_best` scores every event again. Only the series' finished tournaments count. Each row is `{rank, name, tag, points, events, best, firsts, results, you}`: `points` the sum of the event scores that count, `events` the events played, `best` the best placement, `firsts` the events won, `results` `[{event, p, points, counted}]` in the series' order (`counted` false for a score `count_best` leaves out), `name` and `tag` those of the newest event that counts, and `you` true on the caller's own row. The rows are in order of points, then best placement, then events won, then events played; rows equal on those four share a rank (1, 1, 3), and are in name order. No row carries a user ID.

### Settings

| Setting | Default | What it does |
|---|---|---|
| `IKEMEN_TOURNAMENT_SCHEDULE_DAYS` | 90 | How far ahead a start time may be, 1 to 366 days. A scheduled tournament counts toward `IKEMEN_TOURNAMENT_PER_ORGANISER` and `IKEMEN_TOURNAMENT_MAX` from its creation, so this bounds how long a forgotten one holds a place. |
| `IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER` | 10 | Series one account may create, 0 to 1000 (0: no limit). The HTTP key has no limit. |
| `IKEMEN_TOURNAMENT_SERIES_MAX` | 200 | Series on the whole server, 0 to 100000 (0: no limit). A series holds at most 64 tournaments (not a setting). |

## Server modules

[hosting.md](hosting.md) walks through running a server with these modules for your game's players, step by step, with IKEMEN Server Host (`ikemen-host`), which installs them by itself; the [server kit](server-kit/README.md) does the same on Linux. To install them by hand: the runtime entrypoint is `nakama/modules/main.lua`. Install every `.lua` file in `nakama/modules` (twenty-one files) into Nakama's runtime module path; the modules load each other, so Nakama does not start when one is missing:

- `main.lua` — loads the supporting modules. Lua match handlers are resolved by module name through `nk.match_create("ikemen_session", ...)`; the Lua runtime has no `register_match`.
- `ikemen_matchmaker.lua` — uses Nakama's own matchmaker. Buckets come from the client's `+properties.*` query clauses; a `MatchmakerAdd` realtime before-hook writes the server's ranked rules into every ranked ticket (see [Ranked rules](#ranked-rules)), replaces the ranked ticket's Elo with the stored rating (read by `ikemen_rating.lua`, with its settings), appends the mutual Elo window of the player's matching scope to the query, and writes the player's `rank_*` properties for the opponent's found screen over any a game sent (see [Ranked matching scope](#ranked-matching-scope)). It also writes the test AI properties (see [Test AI (online tests)](#test-ai-online-tests)). It creates an `ikemen_session` match for each pair, after checking the pair's test AI values again, and records a ranked session's first set (see [Ranked sets](#ranked-sets)). It refuses Nakama parties (`PartyCreate`, `PartyJoin`, `PartyMatchmakerAdd`): a party's ticket does not go through the `MatchmakerAdd` hook, and the game never uses parties.
- `ikemen_regions.lua` — region priority for quick match and ranked searches (see [Region priority](#region-priority)): the region table, `IKEMEN_REGION_MATCHING`, the region terms the matchmaker's before-hook writes into every ticket, and the `ikemen_region_info` RPC (`{}` → `{version, own_seconds, nearby_seconds, open, enforced}`).
- `ikemen_session.lua` — Nakama coordination match for matched players, signaling, and replay chunks; it does not simulate the fight. In a ranked session it records the next sets, notes a player who leaves before a set is decided, and keeps both players' replay streams, which it stores for moderators. In a tournament session (mode `tournament`, one online tournament set) it tells the tournament's venue when a game was played and when a player left, and writes nothing ranked. It makes its two players' relay (`ikemen_relay.lua`).
- `ikemen_lobby.lua` — authoritative lobbies of up to 8 members (see [Lobbies](#lobbies)): membership, settings, ready states, pairing and tournament scheduling, results, chat, room IDs, connection types and direct round trips, and the relay of the match being played to its spectators, with the catch-up for late ones; it delivers P2P signals only to the member they name, and makes the relay of the pairing playing now (`ikemen_relay.lua`). Its RPCs are `ikemen_lobby_create` (`{settings, game, build}` → `{match_id, code}`) and `ikemen_lobby_find` (`{code}` → `{match_id, code}`). Room IDs are stored as system-owned objects in the `ikemen_lobby_codes` collection and deleted when the lobby ends.
- `ikemen_rating.lua` — per-game Elo storage, with each player's accomplishment stats and the pair objects, by the server's ranking settings (see [Ranking settings](#ranking-settings)), and the `ikemen_submit_result` RPC, which takes the players' claims of a ranked set's winner and settles the set once (see [Claims and ratings](#claims-and-ratings)), then writes the players' leaderboard entries and sends their notifications; `ikemen_get_rating` (`{game}` → `{rating, games, wins, losses, level, level_text, label, title, system, rank_by, stats, titles_held, rank}`, with the tier block or `placement`) reads the caller's rating, `ikemen_leaderboard` a game's leaderboard, `ikemen_ranking_info` how ranking works in a game (see [Levels](#levels)), and `ikemen_ranking_preview` (the runtime HTTP key only) a game's leaderboard under other settings (see [Previewing a change](#previewing-a-change)). It also gives the matchmaker the `rank_*` ticket properties.
- `ikemen_ranking.lua` — the ranking settings, from `IKEMEN_RANKING` (see [Ranking settings](#ranking-settings)): presets, the merging of the layers, the validator, the Elo maths, the levels, the stats, the tiers, placement and the titles, used by the rating module; it registers nothing itself.
- `ikemen_levels.lua` — the older level settings, from `IKEMEN_LEVELS` (see [Levels](#levels)), a layer under `IKEMEN_RANKING`, and the level texts; it registers nothing itself, and logs the levels in effect when the server starts, with the ranked rules (Nakama runs only one `run_once` function per server); it keeps that function's context, with which the rating module logs the ranking settings when it loads.
- `ikemen_match_rules.lua` — the server's ranked rules, from `IKEMEN_RANKED_RULES` (see [Ranked rules](#ranked-rules)), and the rules lobbies keep, used by the matchmaker and the lobby module; it registers nothing itself.
- `ikemen_ranked.lua` — the ranked sets' records and their replays, shared by the modules above and the next one; it registers nothing itself.
- `ikemen_moderation.lua` — the moderator RPCs `ikemen_ranked_list`, `ikemen_ranked_replay` and `ikemen_ranked_settle`, called with the runtime HTTP key (see [Moderator RPCs](#moderator-rpcs)).
- `ikemen_replays.lua` — the players' RPCs `ikemen_tournament_replay_sets` and `ikemen_tournament_replay_file`: a player's settled ranked sets and their kept replays (see [Ranked replays for players](#ranked-replays-for-players)); it writes no records.
- `ikemen_relay.lua` — the relay match of a P2P session's two players (see [The connection ladder](#the-connection-ladder)), which the session and lobby modules make, and the `ikemen_relay` RPC (`{match_id, peer_id}` → `{match_id}`): the caller's relay with `peer_id`, made by the session or lobby `match_id` when it paired the two, error 9 otherwise. It never answers "not found", which a game takes for a server without it. A relay ends when one of its players leaves it, and after 30 seconds without data.
- `ikemen_telemetry.lua` — the route of each pairing's P2P session as the games report it, for the lobby and session modules, which log it (see [Connection telemetry](#connection-telemetry)); it registers nothing itself.
- `ikemen_account.lua` — the `ikemen_account_name` RPC (`{name}` → `{display_name}`), which sets the player's online name, a before-hook that applies the same rules to Nakama's account update, and before-hooks that keep a username Nakama would refuse from failing a sign-in (see [Online names](#online-names)).
- `ikemen_storage_guard.lua` — refuses players' own storage writes and deletes: in every `ikemen_*` collection (ratings, ranked sets, replays, lobby codes), so nobody can write themselves a rating, and by default in every other collection too, since the game stores nothing itself and a player who may store what they like can fill the server's disk (`IKEMEN_STORAGE_GUARD=server` refuses only the `ikemen_*` ones). It also refuses the group and friend requests (`IKEMEN_SOCIAL=on` allows them), joins chat channels without persistence (`IKEMEN_CHAT_PERSIST=on` keeps a game's choice) and limits each player's chat messages (2 KB, 20 every 10 seconds). The modules' own writes are not affected. `main.lua` loads it first. The runtime env value `IKEMEN_STORAGE_GUARD=off` turns the storage part off, only for a scratch test server whose tests seed ratings through players' writes; never on a real server.
- `ikemen_test_ai.lua` — which accounts may use test AI in online tests (`IKEMEN_TEST_AI`, `IKEMEN_TEST_AI_USERS`), for the matchmaker and the lobby module, and the `ikemen_test_ai` RPC (`{}` → `{enabled, allowed, user_id, max_level}`) the game asks before it searches or joins a lobby with test AI (see [Test AI (online tests)](#test-ai-online-tests)).
- `ikemen_tournament.lua` — the tournament server (see [Tournaments (phase 1)](#tournaments-phase-1), [phase 2](#tournaments-phase-2-setups-calls-and-the-venue-board) and [phase 3](#tournaments-phase-3-online-sets)): the RPCs `ikemen_tournament_create`, `_get`, `_list`, `_update`, `_checkin`, `_start`, `_report`, `_dq`, `_redraw`, `_export`, `_delete`, `_join`, `_leave`, `_setup`, `_call`, `_floor`, `_ready` and `_claim`, and the system-owned `ikemen_tournament` collections. It writes nothing else: tournaments never change ratings.
- `ikemen_tournament_core.lua` — the tournament logic, plain Lua with no Nakama calls: entrants and imports, seeding, separation, single and double elimination, pools, Swiss, redraws, results, standings and the export, used by the tournament module; it registers nothing itself.
- `ikemen_tournament_venue.lua` — a tournament's venue, plain Lua with no Nakama calls (it requires only the core): the setups sets are played on, the call queue (which ready set goes to which free setup next, or online to its players' own games), holds, stream marks, why each call ended and the online sets' timers, used by the tournament module; it registers nothing itself.
- `ikemen_limits.lua` — the limits on what one player can make the server do, for the other modules; it registers nothing itself. Per-player rate limits of RPCs, in Nakama's local cache: `IKEMEN_LOBBY_CREATE_PER_MINUTE` (4), `IKEMEN_LOBBY_PER_USER` (lobbies a player made that run at once, 2), `IKEMEN_LOBBY_MAX` (lobbies on the server, 300), `IKEMEN_LOBBY_FIND_PER_MINUTE` (room ID lookups, 10), `IKEMEN_RELAY_PER_MINUTE` (`ikemen_relay` calls, 20); 0 turns one off. Each sender's message budget in a lobby or session (32 messages and 128 KB at once, 6 and 12 KB more each tick); what goes over is dropped. A lobby or session passes on only the IKEMEN op codes a player may send (never the server's own, such as the rematch decision) and, unless `IKEMEN_MATCH_CUSTOM_OPS=off`, mods' own op codes. A lobby counts a pairing's result when both players report the same winner (`IKEMEN_LOBBY_RESULTS=single` takes the first report, as older modules did), and a ranked win over a player with fewer than `IKEMEN_RANKED_NEW_OPPONENT_SETS` ranked sets gains part of what it would (off by default).

The individual Lua modules explicitly import Nakama's `nakama` runtime module; they do not rely on an implicit global.

The matchmaker reads Elo from server-side storage. The client-supplied `elo` field is metadata only and is not used as the trusted rating source.

Ratings change only when both players of a recorded ranked set claim the same winner, or a moderator settles the set. It is not an anti-cheat system. Settlement writes a system-owned `ikemen_settlement/<set ID>` marker with version `"*"` (insert-if-absent) in the same storage transaction as both rating updates and the set's record, so retries and simultaneous claims settle a set once.

Nakama lets every signed-in player write and delete storage objects of their own, in any collection, through its storage API. The ranked records are system-owned and the modules read only those, so a player's own objects in their collections change nothing. A player's rating, though, is the player's own object (which only the server writes): on a server that does not refuse players' storage writes, a player who has no rating yet for a game could write one (with stats and kept titles), which the game's leaderboard would then show. The leaderboards themselves are authoritative: Nakama refuses players' writes to them. `ikemen_storage_guard.lua` refuses those writes and deletes (Nakama keeps one before-hook per API, so another module that registers a before-hook on `WriteStorageObjects` or `DeleteStorageObjects` replaces it, or is replaced).

### Limits and switches for a server host

The modules limit what one player can make the server do. The defaults suit a public server; a server host changes them only with a reason, as Nakama runtime environment values (`runtime.env`, or `--runtime.env NAME=value`; IKEMEN Server Host sets none of these). Install all the modules together, `ikemen_limits.lua` included: a module of a newer version needs the others of its version, and Nakama does not start when one is missing.

| Setting | Default | What it does |
|---|---|---|
| `IKEMEN_LOBBY_CREATE_PER_MINUTE` | 4 | Lobbies one player may make in a minute. |
| `IKEMEN_LOBBY_PER_USER` | 2 | Lobbies one player made that may run at once. |
| `IKEMEN_LOBBY_MAX` | 300 | Lobbies on the whole server. Each lobby has a Lua runtime of its own, so this bounds their memory. |
| `IKEMEN_LOBBY_FIND_PER_MINUTE` | 10 | Room IDs one player may look up in a minute. After 5 wrong room IDs, a player cannot join that private lobby at all. |
| `IKEMEN_RELAY_PER_MINUTE` | 20 | `ikemen_relay` calls (relay tickets) one player may make in a minute. |
| `IKEMEN_LOBBY_RESULTS` | both players | `single` counts the first report of a lobby match's winner, as older modules did. By default both players must report the same winner (see [Matches without a winner](#matches-without-a-winner)); with `single`, either player can claim a win they did not get. |
| `IKEMEN_MATCH_CUSTOM_OPS` | on | `off` stops lobbies and sessions passing on mods' own messages (op codes outside IKEMEN's own range). IKEMEN's own messages are passed on only when a player may send them, whatever this says. |
| `IKEMEN_STORAGE_GUARD` | every collection | Players cannot write or delete storage objects of their own: the game stores nothing that way. `server` refuses them only in the server's `ikemen_*` collections, for a mod that stores players' objects. `off` is for scratch test servers only (tests that seed ratings through players' writes), never for a real server: it lets a player write themselves a rating. |
| `IKEMEN_SOCIAL` | off | `on` allows Nakama's groups and friends, which the game does not use. |
| `IKEMEN_CHAT_PERSIST` | off | `on` lets a game keep chat history in the database. Chat messages are limited to 2 KB, and 20 every 10 seconds per player, either way. |
| `IKEMEN_RANKED_NEW_OPPONENT_SETS` | off | See [Ranked settings](#ranked-settings). |
| `IKEMEN_TOURNAMENT` and the `IKEMEN_TOURNAMENT_*` caps | on | See [Tournament settings](#tournament-settings): `off`, or `list` for only some organisers; open or running tournaments per host (10, of which 1 running) and on the server (100), how far ahead a start time may be (90 days), series per account (10) and on the server (200), entrants (256), sign-up requests (64), setups (64), request size and rates (changes, reads and floor polls). |

For the five rate limits, 0 turns the limit off. Some limits have no setting:

- Each player's messages in a lobby or session: a burst of 32 messages and 128 KB, then 6 messages and 12 KB more each tick (10 ticks a second). What goes over is dropped, and the first drop is logged. A ranked session's replay stream is paced on its own and does not count.
- Messages from someone who is not a member are dropped. A P2P signal goes only to the member it names, or to the sender's opponent when it names none.
- A lobby match's stream header must name characters by roster number and palette, with plain names only; a header that does not is not passed on.
- A lobby nobody joined ends after 15 seconds; a lobby result one player reported and the other never confirmed becomes a no contest after 90 seconds.

The UDP relay (`nakama/udp-relay`, and IKEMEN Server Host's built-in relay) has limits of its own, with flags: at most 16 players at once from one network block (one /24 of IPv4 addresses or one /64 of IPv6; `-max-per-prefix`), so one place cannot fill its table, and a session whose second player has not joined within 60 seconds ends (`-half-open`). Many players behind one carrier's shared address may need a higher `-max-per-prefix`. See [udp-relay/README.md](udp-relay/README.md). Restart the relay after updating it.

### Required Nakama settings

| Setting | Value | Why |
|---|---|---|
| `socket.max_message_size_bytes` | `65536` | The replay stream header is ~6 KB on the wire; Nakama's 4096-byte default disconnects the sender. |
| `matchmaker.rev_precision` | `true` (optional) | Makes Nakama check both tickets' queries. The modules no longer need it: every ranked ticket's query checks both Elo windows (see [Ranked matching scope](#ranked-matching-scope)), and the quick match rules keep each other away either way. |
| `runtime.http_key` | A secret of the server's own | The moderator RPCs accept calls made with it (see [Moderator RPCs](#moderator-rpcs)); Nakama's default, `defaulthttpkey`, is public. |

The ranked sets' rules, time limits and replay retention are runtime environment values (see [Ranked settings](#ranked-settings)), and so are the ranking settings (see [Ranking settings](#ranking-settings)).

The client refreshes its session token before HTTP calls, so the 60-second default `session.token_expiry_sec` is supported. The session and lobby handlers end when their last member leaves; a session nobody joins ends after 60 seconds, a lobby after 15.

## Game compatibility

A netplay session runs both games with the host's sync settings: the strict settings must already be the same in both games (except the Netcode option in a session through Nakama, which always uses rollback netcode, see [Netcode](#netcode)), and the host's other settings apply to the other player for the session. The common files and code are the exception: the `[Common]` section of the configuration (common states, commands, animations, constants and FightFX, Lua modules, and the Lua code the game runs every frame) is never taken from another game or from a replay file. Both games must list the same ones, or the session does not start; a replay whose common files and code differ does not play.

The synchronized replay header carries IKEMEN's sync settings and a SHA-256 content fingerprint. The fingerprint covers the engine version, the active motif and fight-screen definitions, `select.def` (the roster and stage list) and the common FightFX: those the fight screen loads and those the configuration lists (`Common.Fx`), which a client loads with its first match. It hashes file contents rather than absolute filesystem paths, and does not depend on what a client has played before, so a player who has played a match and one who has not agree.

The fingerprint is computed at the first `synchronize()`, before character select, so it does not cover the characters and stages of the match itself. Ranked deployment should treat it as one compatibility layer alongside Nakama game/build identity. The files of the match itself are listed in its match replay (see [What a file holds](#what-a-file-holds)), and a ranked set's replays on the server list them too, but nothing compares them before a ranked match, and the server does not verify results by replaying them.

The replay stream header carries the players' fingerprint, and a spectator's game compares it with its own before it plays the stream (see [Watching a lobby match](#watching-a-lobby-match)).

## Security and privacy

What the game protects when a player plays online, and what it shows to whom:

- **The connection to the server.** With a server profile that sets `ssl` (as every server on the internet should, see [hosting.md](hosting.md)), the game talks to the server over HTTPS and a secure WebSocket and checks the server's certificate, so nobody on the way can read or change the sign-in, the chat or the matchmaking.
- **The account.** A copy of the game signs in with a random device id it keeps in `save/nakama_device_id`. That file is the account: whoever has it signs in as that player, so it must never be shared, and a game must not ship its developer's.
- **Regional servers.** On a server of a game's signed list that is not one of its shipped install-scoped servers, the game signs in with a device id derived for that server only, so its operator cannot use it on any other server (see [Regional servers: the signed server list](#regional-servers-the-signed-server-list)). Finding the nearest server shows each listed server's operator your IP address; the game asks first.
- **The fights.** Every packet between the two players' games, on every way they connect (direct, IPv6, the relay through the server), is encrypted and authenticated (AES-256-GCM) with keys the two games agree on through an X25519 key exchange in their signals (see [P2P primitive](#p2p-primitive)). Nobody else, other members of a lobby included, can read a fight, change it or add to it, and only the paired player's game can complete the handshake. The server passes the signals on, so it could come between the two players; it is trusted.
- **What the opponent learns.** A direct connection needs each game to know the other's addresses, so the opponent's game gets your public IP address and port, your addresses on your own network and, from the ladder's second step, your IPv6 addresses. A fight that runs through the relay keeps the two players' addresses from each other; the server sees them, as it always does. A lobby member who watches your match learns nothing of you through the lobby; only a direct watch link, which both of you must have turned on (`Netplay.DirectWatch`, off by default, see [Direct watch links](#direct-watch-links)), gives the watcher your addresses, and you the watcher's.
- **What the other game cannot change on yours.** A netplay host's settings apply to your game for the session, but never your common files and code (see [Game compatibility](#game-compatibility)) and never your own debug switches: disk logs (`StateLogsEnabled`, `GgpoLogsEnabled`) and the desync test (`DesyncTest`, `DesyncTestFrames`, `DesyncTestAI`) stay as your own configuration has them.
- **The router.** Only when no direct connection has worked after 4 seconds does the game ask the router (PCP, NAT-PMP, then UPnP) to forward one UDP port to it: for 15 minutes, renewed while the session lasts, and closed again when the session ends and when the game exits; never for good. Only the router itself is asked, and the forwarded port reaches only the game's own socket, which takes nothing but the opponent's sealed packets.
- **The relay.** A fight that falls back to the relay runs through a relay match that only its two players can join, and that limits what each sends through it. With a game from before the server's relay, or on a server without the relay module, it runs through a Nakama relayed match instead: Nakama lists those, so any signed-in player can find the one a fight falls back to and join it. They can neither read nor change the fight, but they can send the two players a flood of data of their own and spoil that fight.
- **What the server sees.** Accounts and online names, chat, matchmaking and lobbies, the claims of ranked sets and, for its moderators, the ranked sets' replays; not the fights.

[hosting.md](hosting.md#12-security-checklist) has the server host's side.

## Current implementation boundary

Implemented in this tree:

- Nakama REST device authentication, and online names chosen in the game and shown on the fight screen.
- Nakama realtime WebSocket connection and event dispatch.
- Ranked/unranked matchmaker tickets.
- Automatic join of the Nakama coordination match after matchmaking.
- Ranked sets: the server records each set of a ranked session, accepts one claim of its winner from each of its two players, changes the ratings once per set when the claims agree, and keeps both players' replays of the set for its moderators, who list the sets, export and watch the replays, and settle or void sets (see [Ranked sets](#ranked-sets)).
- Ranking settings per server and per game (`IKEMEN_RANKING`: Elo presets and tuning, levels, accomplishment stats and titles), a leaderboard per game, and a notification of each ranked set's result, which the game shows while it searches for a ranked match and after each set (see [Levels](#levels)).
- The screen after a ranked set, which waits for the set's result in both games and ends on the same frame in both (the ready bit), and claims sent again until their answer is final, kept in `save/ranked_pending.json` across restarts (see [The screen after a ranked set](#the-screen-after-a-ranked-set) and [Claims sent again](#claims-sent-again)).
- Online play through Nakama with rollback netcode always (see [Netcode](#netcode)).
- Authoritative lobby creation/listing and up-to-8 lobby state.
- Lobby ready states, queue and winner-stays rotation, round-robin and bracket tournaments, host settings and actions, room IDs and private lobbies, and lobby chat.
- The tournament server's first phase: entrants, imports, seeding and separation, single and double elimination, pools into a bracket, Swiss and redraws, check-in, results and claims, standings and the export, through RPCs (see [Tournaments (phase 1)](#tournaments-phase-1)).
- Its second phase, on the server: setups, the call queue, setups' reports and disputes bound to set generations, the venue board and organiser desk (`ikemen_tournament_floor`), self sign-up, event match rules and best-of per stage (see [Tournaments (phase 2)](#tournaments-phase-2-setups-calls-and-the-venue-board)). Online tournament sets (sessions, calls to players' own games) and bracket-site sync are not built yet.
- Lobby screens (lobby search, lobby settings and the lobby room, with states before, during and between matches) configured by the screenpack's `[Lobby Info]` and `[LobbyBgDef]`, and lobby matches played over the P2P netplay session.
- Lobby game/build compatibility checks (for lobbies created with a game and build).
- Watching lobby matches from the players' replay stream, from the start or late (the lobby keeps the match's stream), Turns matches included; spectators with different content are refused.
- Connection types (wired, Wi-Fi, mobile) and round trips measured over the players' direct connection, shown in lobbies.
- Nakama chat.
- Rollback replay publication with a configurable delay and rollback invalidation.
- Match replays: one file per match, for online versus and co-op matches, local versus matches (an option) and matches against the CPU in the modes a game lists, with the match's description, the players' accounts, the rules and state it started with and its inputs, played from the replay menu without the menus that led to the fight.
- Client-side replay chunk buffering per stream, including out-of-order chunk acceptance with contiguous-frame advancement.
- STUN Binding Request parsing, host/server-reflexive candidate gathering, and UDP hole punching.
- The connection ladder: IPv6 host candidates, a port the router opens (PCP, NAT-PMP or UPnP), and a relay through the server when the IPv4 path does not work: a relay match that admits the two players alone, or a Nakama relayed match with an older game or server (see [The connection ladder](#the-connection-ladder)).
- Matchmaker pairing into an IKEMEN netplay session over the P2P socket (KCP stream for the session, a GGPO channel per match).
- Lua/main-thread event marshalling.
- Explicit Nakama Lua server module entrypoint and match-handler registration.
- Motif-backed spectator loading UI with a fallback to the existing title loading motif.

Still requiring completion or validation:

- Watching matchmaker (quick and ranked) matches as they are played: a quick match's stream reaches only the coordination match's members, the two players, and a ranked session's streams are kept for moderators; nothing loads the fight for anyone else.
- Automatic verification of ranked results by replaying a set's replay on the server (moderators watch the replays instead; settlement itself is atomic).
- Online co-op runs: a co-op fight can fail to start with a netplay "Synchronization error" (the two games' menu lockstep frame counts differ when the fight starts), which ends the session. It has been seen at the fight after a co-op match and at a run's first fight, and predates match replays. The fights played before it keep their match replays.
- Meaningful `currentContentFingerprint()` coverage for production compatibility gating.
- Production Nakama deployment configuration and two-peer testing across real internet NATs (tested so far in a Linux network-namespace NAT lab). The router ports were tested against simulated PCP, NAT-PMP and UPnP routers, not real ones, and the Windows lookup of the default gateway has been built but not run on Windows.
- Relays that anyone can flood, for a while yet. The server's relay admits only the two players, but a pair in which either game is from before it, and every pair on a server whose modules predate `ikemen_relay.lua`, still falls back to a Nakama relayed match, which any signed-in player can find and join: they cannot read or change the players' data, but they can flood that relayed session (see [The connection ladder](#the-connection-ladder)). This ends once the server and both players' games are updated. The server's relay costs its tick's delay instead: about 8 ms each way on average, at most 17.

## Shipped client server profiles

Distributed game builds can ship `data/online/servers.json` with the game's intended Nakama deployments. Calling `nakama.connect()` with no arguments starts from the profile marked by `default`; a game can override individual fields or select another profile with `server_id`. STUN servers listed in the selected profile become the default P2P STUN list.

Example:

```json
{
  "version": 1,
  "default": "official",
  "servers": [
    {
      "id": "official",
      "name": "Official Online Server",
      "host": "online.example.com",
      "port": 7350,
      "server_key": "defaultkey",
      "ssl": true,
      "status": true,
      "game": "my_game",
      "build": "1.0.0",
      "region": "us-west",
      "stun_servers": ["stun.l.google.com:19302", "stun.cloudflare.com:3478"]
    }
  ]
}
```

This file is a client connection profile, not a secret. Replace it per distributed game build so ordinary players do not need to configure their Nakama endpoint manually.

A profile may also set `username` and `device_id`. The client signs in with a device ID, kept in `save/nakama_device_id` unless the profile gives one. `username` names the account when the device's account is first created; when Nakama would refuse it (taken, over 128 bytes, or with control characters or `[]`), the server generates one, and an existing account keeps its name. Players see a username only until they choose an online name (see [Online names](#online-names)). A shipped profile, which every player shares, normally leaves `username` out. Separate profile files with their own `username` and `device_id`, loaded with `-nakama-config <file>`, are useful for testing several clients on one machine.

### Regional servers: the signed server list

A game whose creator runs servers in several regions (with IKEMEN Server Host, see [hosting.md](hosting.md)) ships a `directory` in `data/online/servers.json` beside the usual profiles. The game then downloads the creator's signed server list, offers its servers beside the shipped ones, and finds the nearest. A file without `directory` works exactly as before: the shipped profiles only (and the servers the player adds, see [Adding a server](#regional-servers-the-signed-server-list) below), and the game makes no request for a list and pings nothing. Older builds ignore the field.

```json
{
  "version": 1,
  "default": "home",
  "servers": [
    {"id": "home", "name": "Demo Online", "host": "online.example.org", "port": 443, "server_key": "...",
     "ssl": true, "status": true, "game": "demo", "build": "DemoOnline1", "region": "us-west",
     "stun_servers": ["stun.example.org:3478"], "device_id_scope": "install"}
  ],
  "directory": {
    "v": 1,
    "list_id": "lst_0123456789abcdef",
    "urls": ["https://online.example.org/.well-known/ikemen/servers.json"],
    "keys": ["ed25519:..."],
    "recovery_keys": ["ed25519:..."],
    "min_seq": 1796158800,
    "snapshot": {"format": "ikemen-host/server-list/v1", "payload": "...", "sigs": [...]}
  }
}
```

- `keys` are the creator's root keys and `recovery_keys` their recovery keys (Ed25519). A list counts only when one of them signed it, or a publishing key they delegated (`nakama/hostproto`, the same code IKEMEN Server Host uses). A list with a lower sequence number than one already seen, or below `min_seq`, is refused, and keys the creator revokes stay revoked.
- `snapshot` is the signed list when the zip was made. The game checks it like a download, so a first start offline already offers the regional servers, and any newer list replaces it.
- The regional servers are never written into `servers`: older builds would offer them and sign in there with the install's device ID.
- IKEMEN Server Host reads the same `directory` when someone offers to host with a **host code** ([hosting.md](hosting.md#6-invite-regional-hosts)): the host picks the game folder, and the app finds the creator's list and keys there, so no fingerprint is needed. A zip made without `directory` can't be used that way; the creator's invite codes still work.

The game downloads the list 2 seconds after the title menu is up, when the server menu opens and at most every 30 minutes otherwise, from `urls` (and from the list's mirrors only once the player allowed contacting the listed servers; without that yes, a list no URL gave stays the one cached or shipped): at most 3 requests at once, 6 seconds and 256 KiB each, no redirects. The list accepted last is kept in `save/online_servers_cache.json` (its revoked keys also in `save/online_servers_revoked.json`). The servers offered are the shipped profiles of the default's game and build, plus the list's active entries when the list is for the same game and build; paused entries are left out. After the list's `expires_at` the server menu says it was not updated since its date, and 30 days later its own entries are hidden, leaving the shipped servers. With every key revoked the server list is disabled and the shipped servers are used.

**The automatic choice.** Before the first connection of a game whose list offers two servers or more, the game asks once whether it may contact each server to find the nearest ("Find the nearest" or "Always use <default>"); the answer can be changed in the server menu. With the player's yes it pings each server's `/healthcheck` (a warm-up, then the fastest of three; 8 at once, 6 seconds for all) and picks the lowest; a tie or no answer picks the shipped default. Meanwhile `online.f_ensureConnected` shows "Finding the nearest server..." (`online.text.finding_server`, at most 7 seconds). The choice is kept in `save/online_server_choice.json`. Once the player has signed in on the chosen server, the game never moves them by itself, since name, rating and friends are separate on each server: when another server is at least 40 ms faster three times in a row, the player is told "A closer server is available" instead. Only when their server leaves the list, or is paused, does the game pick again and say so. `-nakama-server <id>` (a shipped profile or a listed server) wins over all of this.

**Players who already have an account.** A player who had signed in before the game had a list (`save/nakama_device_id` exists, no choice file yet) counts as signed in on the shipped default, so an update that adds regional servers never moves an existing account. They are still asked the same question once, when the list offers two servers or more, with one more sentence: they stay on their server, and the game only tells them when another one is closer (`servers.text.ask_auto_stay`). With their yes the game pings the servers once, before that connection ("Looking for a closer server...", `online.text.checking_server`), and when another server is closer by the same rule as above (at least 40 ms faster, or theirs did not answer) it says so once: "A closer server is available: <name>. Your name, rating and friends there would start fresh. You stay on <server> unless you switch in the SERVER menu." The game never switches for them. With their no, nothing is contacted: no ping and no mirror. The check is done once some server answered (`closer_check` in the choice file); when none did, it is tried again the next time they go online (in a later run) or when the server menu pings; the notice shows then, or in the server menu. The same one-time check runs for any player whose automatic choice is already signed in when they turn the automatic choice on in the server menu.

**The choice file.** `save/online_server_choice.json` keeps the player's choice between runs: `v` (the file's format version), `mode` (`auto` or `manual`), `auto_allowed` (the answer to the question; missing until asked), `server_id` (the server chosen), `picked_at`, `list_seq` (the list it was chosen from), `logged_in` (signed in there, which makes an automatic choice stay put), `pings_ms` (the last pings, by server id), `better` (`id` and `count`: the server that was at least 40 ms faster, and in how many refreshes in a row) and `closer_check`, the one-time check for a player who already had an account: missing or `""` while it was not asked for, `due` once the player allowed the pings, and `done` once some server answered them.

**Device IDs per server.** `device_id_scope` is `install` (the default) or `server`. On the shipped profiles of the `install` scope the game signs in with `save/nakama_device_id`, as always. On every other server, list entries and servers the player added included, it signs in with an ID derived for that server's host and port, `s1` and 40 hex digits of HMAC-SHA256(install ID, `ikemen-device/v1\0` + host + `:` + port): stable for that server, and useless anywhere else, so the operator of a listed server cannot take over the player's accounts on other servers with it. A list entry gets the `install` scope only when its host and port are those of a shipped `install` profile, whatever its id. A server the player added never does (see below). A ranked claim keeps the ID it was played with.

**Official and unofficial servers.** The game's official servers are its shipped profiles and the entries of the creator's signed list: their ladders are the game's ranking. A server the player adds is unofficial. Every server keeps its own ladder anyway, under its own runner's `IKEMEN_RANKING` (see [Ranking settings](#ranking-settings)), so ranked play on an unofficial server is allowed; the game only says what it counts for. Before a ranked search on an unofficial server it asks, once per server per run: "UNOFFICIAL SERVER. RANKED SETS HERE COUNT ONLY ON THIS SERVER'S OWN RANKING, NOT ON THE GAME'S." (`[Lobby Info]` `serverpicker.ranked.unofficial.text`; no goes back to the menu). Its RANKINGS screen shows "UNOFFICIAL: RANKING OF <server> ONLY" (`rankings.unofficial.text`), and its HOW RANKING WORKS page starts with the same line. On official servers nothing changes, and the text after a ranked set is the same everywhere.

**Adding a server.** ADD SERVER (in the server picker and the server menu) asks for the address, `host` or `host:port` (a DNS name, an IPv4 address or an IPv6 address in brackets, `[2001:db8::1]:7350`; no `http://`, path or user name; port 7350 when left out), then the server key its runner gives out (1 to 128 printable ASCII characters, no spaces), then a name (up to 32 characters; empty uses the address). The connection uses TLS when the port is 443. The servers are kept in `save/online_servers_added.json` (`{"v": 1, "servers": [{"id", "name", "host", "port", "ssl", "server_key", "added_at"}]}`, written through a temporary file like the other save files), at most 32. A server's id is `added-` and 10 hex digits of SHA-256 of its lower-case `host:port`, so it never matches an official id, and adding the same address again changes that entry (its name, key or TLS). The address of an official server (a shipped profile of any build, or a list entry) is refused ("already one of the game's own servers: choose it in the list"), so the same server is never both; when a list later offers an address the player had added, the list's entry is offered and the added one is hidden. The remove key (`serverpicker.remove.key`, start or `d` by default; a key that also confirms on the screen confirms) removes a server the player added, after a question; removing the chosen server goes back to the default choice. The game and build of an added server are the default profile's, and so are its STUN servers.

**A profiles file from an organiser.** A tournament or a LAN party can hand players a profiles file, in the shape of `data/online/servers.json`, to put in `save/online_servers/` (any name ending in `.json`). The game reads its servers at start as added servers, with `host`, `port`, `ssl`, `server_key` (Nakama's `defaultkey` when empty) and `name`; a `device_id`, `username`, `device_id_scope`, `game` or `build` in the file is ignored. They count toward the 32, cannot be removed in the game (the message names the file to delete) and are not written to `save/online_servers_added.json`.

**Added servers and the automatic choice.** Added servers are never picked by the automatic choice and never count for it: not for `auto_available` (two official servers or more), `pick_due`, the closer-server notice or the notice of a server that left the list. The choice file may name one only as a manual choice. The automatic pick pings the official servers only; the server menu's pings include the added ones.

**Device IDs of added servers.** An added server always signs in with the ID derived for its own host and port, never with `save/nakama_device_id` or an official server's ID, even when its host is a shipped server's on another port. So a server someone asks players to add cannot take over their accounts anywhere else.

**The server menu.** The title menu item `onlineserver` (`;menu.itemname.onlineserver = ONLINE SERVER` in the default motif; put it in a screenpack's `menunetwork` submenu before its Back) opens `external/script/servers.lua`. It lists AUTOMATIC (NEAREST) and then each server with its region, operator and ping and an OFFICIAL or UNOFFICIAL tag (where lobby search shows a lobby's phase), the servers the player added last, then ADD SERVER; it always says "Name, rating and friends are separate on each server."; switching asks first. The remove key (`serverpicker.remove.key` without the screen's confirm keys: `d` by default, since start confirms here) removes a server the player added; the details of such a server say so (`servers.text.remove_note`). It uses the lobby search screen's elements and keys (`[Lobby Info]` `browser.*`, `[LobbyBgDef]`), and its texts are in `servers.text`.

**The server picker.** With `[Lobby Info]` `serverpicker.popup = 1` (the default is 0: the items start as before), choosing `onlinematch`, `onlineranked`, `onlinelobby` or `onlinerankings` first opens a small menu over the title menu: CHOOSE A SERVER, one row per server (its name, region, ping and OFFICIAL or UNOFFICIAL tag), then ADD SERVER and BACK. It shows with a single server too, since ADD SERVER is there. The cursor starts on the current choice; confirming another server chooses it (`nakama.selectServer`, which ends a connection to another server), confirming the current one keeps the choice as it is, automatic included, and the mode goes on (a quick match's settings screen comes after it). BACK and cancel return to the menu with nothing started. `-nakama-server` and a `-menu` path that ends on the item skip it, and the first-run question of the automatic choice and its notices come as before, when the game connects. Its look is `serverpicker.*` ([lobby-screenpack.md](lobby-screenpack.md#server-picker)).

**Region rows of one server.** One server can serve several regions: give it one shipped profile per region in `servers`, each with the same `host`, `port`, `server_key` and `device_id_scope`, its own `id` and `region`, and optionally `region_label` (shown in place of the region table's label):

```json
"servers": [
  {"id": "home", "name": "Demo Online", "host": "online.example.org", "port": 443, "server_key": "...",
   "ssl": true, "status": true, "game": "demo", "build": "DemoOnline1", "region": "us-west"},
  {"id": "home-eu", "name": "Demo Online", "host": "online.example.org", "port": 443, "server_key": "...",
   "ssl": true, "status": true, "game": "demo", "build": "DemoOnline1", "region": "eu", "region_label": "Europe"}
]
```

Keep the id players already have on its old row (the choice file stores the id). The rows share one account and one ranking, so the game treats them as one server: it pings one of them and gives the result to all; the automatic choice needs two distinct servers (one host with region rows asks nothing and pings nothing); a pick chooses the server by ping and keeps the region row in use when it is one of the winner's; the closer-server check, its notices and "no longer listed" never name a row of the current server; choosing another row keeps the sign-in (`sticky`) and, while connected, the connection, and the next search uses the new region. The picker lists a server's rows together, in shipped order, and the ONLINE SERVER screen asks "Play from <region> first? Same account and ranking." for them (`same_account`), and shows its footer about separate accounts only with two servers or more (`groups`). Older builds ignore `region_label` and list the rows as separate servers on the same account.

Region rows are shipped profiles, not signed-list entries: a signed list refuses a host and port listed twice, and older builds would treat its rows as servers with separate accounts. A creator who runs servers in several places lists those servers in the signed list as before; a server with region rows is one of them.

**First-start region from the time zone.** The time zone picks the region row of the player's server to search from first; it never picks a server. The game reads the zone once: `TZ`, `/etc/timezone` or the `/etc/localtime` link on Linux, macOS and iOS; the `persist.sys.timezone` property on Android; the registry's `TimeZoneKeyName` on Windows. A zone name maps by a table (Pacific and Mountain time and Hawaii to `us-west`, Central and Eastern time to `us-east`, Mexico, Central America and the Caribbean to `latam`, `Europe/*` to `eu`, `Africa/*` to `af`, Asian zones by country, Russia from the Urals to Krasnoyarsk and Greenland to `eu`, the Russian Far East, Guam and the Northern Marianas to `asia`, `Australia/*` and other `Pacific/*` zones to `oce`), else by its standard UTC offset; a Windows key maps by a table, else by the system's offset. With no zone name at all (no `TZ`, no `/etc/timezone`, and an `/etc/localtime` that is a copied file rather than a link) the system's standard offset is used, unless it is UTC all year. `UTC`, `GMT` and `Etc/*` give no guess, so a device whose clock is set to UTC moves nobody. The guessed region's row is used, else the first row among its nearby regions (its own neighbours in the order the table lists them, then the regions that list it), else the row the game would have used.

The guess applies where the game has no choice of the player's to keep: to the shipped default when there is no choice (also without a `directory`; nothing is saved, and the guess is the same at every start) and inside the winning server of an automatic pick. It never replaces a manual choice, a signed-in choice or a recent automatic pick. Once, an automatic choice (signed in or not) on a server with region rows moves to the guessed row, keeping the sign-in, with the notice "Searching from <region> first (your time zone). Change it in the SERVER menu."; the choice file then has `region_guessed: true`. Manual choices are never moved.

**Privacy.** The automatic choice contacts each listed server's `/healthcheck`, which shows that server's operator, who may be another person than the game's creator, the player's IP address; no account data is sent. The game asks before it does so, and "Always use <default>" turns it off. The list's mirrors are run by the same operators and are fetched under the same answer.

```lua
nakama.serverList() -> {
  state = "idle"|"fetching"|"pinging"|"ready",
  auto = bool,             -- the automatic choice is in use (no manual choice)
  auto_allowed = bool|nil, -- the answer to the question (nil: not asked yet)
  auto_available = bool,   -- a directory, 2 servers (hosts) or more, no -nakama-server
  pick_due = bool,         -- the question applies: a pick, or for a sticky player the
                           -- closer check, would run once allowed (online.lua asks then)
  selected = "<id>", selected_name = "...", default = "<id>", title = "...",
  sticky = bool,           -- signed in on the selected server
  better = "<id>"|nil, better_name = "...",
  list_seq = n|nil, updated = "YYYY-MM-DD"|nil, stale = bool, disabled = bool,
  notice = "..."|nil, notice_id = n,  -- "Your server ... is no longer listed. ..." or the
                                      -- closer check's "A closer server is available: ..."
  flag_server = "<id>"|nil,  -- -nakama-server's server
  groups = n,              -- distinct servers (host and port): a server's region rows are one
  servers = {{id, name, region, region_label, operator, ping_ms (-1: unknown),
              source = "shipped"|"list"|"added", selected,
              official = bool,     -- false for a server the player added
              same_account = bool, -- another region row of the selected server
              host, port}, ...}    -- host and port: added servers only
                                   -- official first by their server's ping (unknown last), a
                                   -- server's region rows together in shipped order; then
                                   -- added by name. region_label: the row's, else the region
                                   -- table's label, else the id
}
nakama.refreshServers(ping[, {force = bool, delay_ms = n}])  -- in the background; "servers" events
nakama.selectServer(id)       -- an id or "auto"; true, or false and the reason; disconnects
                              -- from another server (another region row of the connected
                              -- server keeps the connection and takes the new region)
nakama.setAutoAllowed(bool)
nakama.serverReady() -> bool  -- false only while an automatic pick, or a sticky player's
                              -- closer check, runs
nakama.addServer({name = "...", address = "host[:port]", ssl = bool|nil, server_key = "..."})
                              -- -> id, or nil and the reason; ssl nil: TLS on port 443
nakama.removeServer(id)       -- -> true, or nil and the reason; added servers only (not
                              -- those of save/online_servers/); disconnects from it
```

### Friends' rooms

A room is a private server that a player opens on their own computer through the program `nakama-room` ([room/README.md](room/README.md): what it is, for players too). While the player is in one, it is in `nakama.serverList()` as a server with `room = true` and is the selected one. Android and iOS builds have no program for it: `hostRoom` and `joinRoom` then say why.

```lua
nakama.hostRoom({name = "...", type = "lobby"|"tournament"|"server"})  -- true, or false and the reason
nakama.joinRoom("ABCD-EFGH-JKMN-PQRS")  -- true, or false and the reason
nakama.leaveRoom()            -- closes it, for the host
nakama.copyRoomCode() -> bool -- puts the code on the clipboard
nakama.room() -> {
  state = ""|"starting"|"open"|"waiting",  -- "": in none; waiting: the host was lost
  hosting = bool, type = "lobby"|"tournament"|"server", code = "...", name = "...",
  guests = n,                 -- the host's; without the host
  findable = bool,            -- it was found or announced on the Internet
  in_use = bool, id = "...",  -- its server is the selected one; its id in the list
  problem = "...",            -- for the player; with state "", why it ended
  slow = ""|"hide"|"router"|"blocked"|"unknown",  -- why matches have more delay,
                              -- when this player's side is the reason
}
```

For tests, an engine built with `-tags nakamatest` reads `IKEMEN_NAKAMA_TEST_RESOLVE=name=127.0.0.1:port,...` (a host, or host:port, mapped to a local address for the list, the pings and the Nakama client) and `IKEMEN_NAKAMA_TEST_CA=<pem file>` (a test CA). Release builds never read them.

## Optional dedicated-server launcher

Dedicated servers are optional. A normal player does not need a local Nakama process when the game ships with a remote profile. A community that wants to operate its own deployment can use IKEMEN's headless command-line server tools:

```text
Ikemen_GO -server-wizard
Ikemen_GO -server -server-config save/server.json
```

`-server-wizard` is intentionally headless: it prompts in the terminal and writes an IKEMEN server-manager JSON profile, `save/server.json`. It gives a new server keys of its own, each 16 bytes from the system's cryptographic random generator, in hex, and writes them to the profile, which only its owner can read (mode 600; on Windows, the folder's permissions apply): keep it out of the game you ship. Run again on the same profile, the wizard edits it, and Enter keeps each value, the keys included; it shows the database's address (`database_dsn`) with `xxxxx` in place of its password. The wizard also writes a companion `save/server-client.json` profile, with the server key and two public STUN servers, that can be copied into `data/online/servers.json` after the public hostname, key, and TLS settings are verified.

| Profile field | Nakama setting | What the wizard writes |
|---|---|---|
| `server_key` | `socket.server_key` | A random key. Every copy of the game carries it in its client profile, so it is not a secret. |
| `http_key` | `runtime.http_key` | A random key; it allows the moderator RPCs (see [Moderator RPCs](#moderator-rpcs)). |
| `session_key`, `refresh_key` | `session.encryption_key`, `session.refresh_encryption_key` | Random keys, which sign the players' sessions. |
| `console_address` | `console.address` | `127.0.0.1`: the web console is reachable from the server's computer only (from elsewhere, through an SSH tunnel). |
| `console_user`, `console_password` | `console.username`, `console.password` | `operator`, and a random password. |
| `console_signing_key` | `console.signing_key` | A random key, which signs the console's sessions. |
| `mfa_key` | `mfa.storage_encryption_key`, and the console's | A random key. |
| `nakama_modules` | `runtime.path` | `nakama/modules`, this fork's server modules; a relative path starts in Nakama's working directory (`working_dir`, or the game's folder). |
| `ranked_best_of`, `ranked_switch_sides`, `winner_keeps_selection`, `ranked_rules` | `runtime.env` `IKEMEN_RANKED_RULES` (see [Ranked rules](#ranked-rules)) | The set length (3, the wizard asks), side switching and winner-keeps-selection, and `ranked_rules`: an object with the match rules (`rounds`, `time`, `life`, `game_speed`, `max_draw_games`, `auto_guard`, `guard_break`, `dizzy`, `red_life`, each optional, the built-in value when left out; the wizard asks for `rounds` and `time`, 0 leaving them out). Values out of range are clamped when the profile loads. |
| `ranking` | `runtime.env` `IKEMEN_RANKING` (see [Ranking settings](#ranking-settings)) | The ranking settings: one entry, such as `{"preset": "elo_upset_rule"}`, for every game, or a whole value, `{"default": ..., "games": {...}}` (an object with `default` or `games` is a whole value). The wizard asks for the preset (`classic_elo`, `elo_upset_rule`, `glicko2` or `ladder_points`), the tiers (`none`, or `metals`: the metal tiers, by points under `ladder_points`) and the levels (the label, and the level of a new player with the level 1000 rating points higher, such as `9001 1e9`; `none` for the plain ratings), keeping the entry's other fields; titles and tuning are edited in the profile. Left out: no `IKEMEN_RANKING`, so classic Elo, unless your own Nakama configuration file sets it. |

`-server` checks the profile's `ranking` with the modules' own validator before it starts Nakama, with the `IKEMEN_*` values of the profile's own Nakama settings file (`nakama_config`), and prints each game's settings and any problem (problems are warnings: the server still starts, leaving out what is wrong). Nakama's log has the settings in effect. `Ikemen_GO -server-check-ranking [file]` runs the same check alone, on the profile or on another file (see [Checking settings](#checking-settings)).

`-server` launches the configured Nakama executable as a child process, forwards its stdout/stderr, and can append to a configured log file (mode 600). It hands Nakama the settings above in a file of its own, `save/server-nakama.yml`, and the profile's database (`database_dsn`), whose address holds the database's password, in another, `save/server-nakama-database.yml`, which it removes when the profile names no database. It writes both each time it starts Nakama, with mode 600, so the secrets and the database's password stay off Nakama's command line, which other programs on the computer can read, and out of the command line `-server` prints (which shows the server key as `(hidden)` too). Nakama reads `save/server-nakama.yml` first, then the Nakama configuration file of your own that `nakama_config` names, if it exists, which overrides it, and the database file last, which overrides both. The profile's ports, server key and bind address come as command-line flags, which override all three, and `extra_args` come last.

On Windows the game is a windowed program, which Command Prompt and PowerShell do not wait for: they would show their prompt again at once and read the keyboard alongside the wizard. So `-server-wizard` and `-server` each open a console window of their own, which also shows them when a shortcut starts them. When the wizard ends or Nakama stops, the window asks for Enter before it closes; the server's closes by itself after a minute, so that a program that restarts the server can. A stream redirected to a file, a pipe or `NUL` stays so, and the wizard with its input redirected (`< answers.txt`, or `< NUL` to take every default) or `-server` with its output redirected (`> server.log 2>&1`) opens no window, as scripts and service managers need.

A profile written before these settings existed, or by hand from `nakama/server.example.json`, which has no keys, gets them at its next start: random secrets, saved to the profile, which then only its owner can read, so that they stay the same from one start to the next; the console on `127.0.0.1`, with the user `operator`; and the modules from `nakama/modules`, or from `data/modules`, Nakama's own default, when the modules are there. `-server` says what it added and where the console is. It keeps the profile's server key, which the copies of the game carry, and warns when that is Nakama's default, `defaultkey`. It refuses to start with a secret set to Nakama's public default (`defaulthttpkey`, `defaultencryptionkey`, `defaultrefreshencryptionkey`, `password`, `defaultsigningkey`, or the MFA key `the-key-has-to-be-32-bytes-long!`), which would let anyone act as the server, and warns about a console that other computers can reach and about a profile that other users can read.

IKEMEN is the launcher/manager; it does not embed the Nakama server or its database. The community server still supplies the Nakama binary and the database. [hosting.md](hosting.md) walks through running a server for the internet, step by step, with IKEMEN Server Host (`ikemen-host`, for Windows, macOS and Linux), which downloads and runs Nakama, its database and Caddy with these modules. On Linux, the [server kit](server-kit/README.md) is the alternative: shell scripts and systemd services around Nakama Matchmaker's `nakama-matchmaker-server`, which also runs the database and adds the community module (see [Server modules](#server-modules)).

The dedicated server configuration includes the intended matchmaking, lobby, ranked, spectator, chat, queue/winner-stays defaults and port assignments so the community deployment is documented in one place.
