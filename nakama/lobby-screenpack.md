# Online lobby screens

An online lobby is a room on the online server where up to eight players gather to play one-on-one netplay matches in turn. Players find a lobby in a list of public lobbies, or join a private one with its room ID. In the lobby room, each member marks themselves ready; the lobby pairs ready members, the two paired players play their match over a direct connection between their machines, and the other members see who is playing, can watch the match a few seconds behind the players, and then see the result, before the next pairing starts. Players appear in lobbies under the online name they choose.

The lobby has three screens:

- **Lobby search**: the list of public lobbies, the details of the highlighted one, this player's online name, and actions to join, refresh, create a lobby, join by room ID, filter the list and change the name.
- **Lobby settings**: the lobby's name, size, format, match rules and spectators; used to create a lobby, and by the lobby's host to change it.
- **Lobby room**: the members with their state, connection type (wired, Wi-Fi or mobile), connection quality, region (set in each player's server profile) and record; the room menu; what the lobby is doing (waiting for players, a match being played, the last result); and the chat. Members who are not playing can watch the match being played from here.

`external/script/lobby.lua` draws these screens, and the online name entry, from the screenpack: texts, fonts, sprites, boxes, menus and positions from `[Lobby Info]`, the background from `[LobbyBgDef]`, the music from `[Music]`, and message boxes from `[Warning Info]` as on other screens. The engine's built-in defaults (`src/resources/defaultMotif.ini`) define a complete 320×240 `[Lobby Info]` layout, so the lobby works with a screenpack that sets none of these keys; a screenpack that restyles the lobby sets only the keys it changes. Two kinds of text are not screenpack keys and appear as they are, in English: messages from the server (a refused join such as "Lobby is full", or "Slow down" in chat) and the connection failure messages of the online scripts.

The same `[Lobby Info]` section styles the RANKINGS screen and the TOURNAMENTS screens (the server's tournaments: sign-up, sets, standings, setup mode for the PCs sets are played on, the venue board and the organiser's menu, drawn by `external/script/tournament.lua`); see [Rankings](#rankings) and [Tournaments](#tournaments).

How the server runs a lobby (who plays whom, formats, tournaments, results without a winner, host actions, room IDs, watching) is described in [README.md, Lobbies](README.md#lobbies), and online names in [README.md, Online names](README.md#online-names). This document describes what the screens show and how a screenpack configures them.

## Adding the lobby to a screenpack

The lobby is opened from a title menu item named `onlinelobby`. The default title menu does not include it; a screenpack adds it where it wants it, for example in its network submenu:

```ini
[Title Info]
menu.itemname.menunetwork.onlinelobby = ONLINE LOBBIES
```

The game also needs a server profile (`data/online/servers.json`, see [README.md, Shipped client server profiles](README.md#shipped-client-server-profiles)), and fonts that can show every online name.

### Fonts

Online names are chosen from the characters the lifebar's name fonts can draw, because the fight screen shows each player's name in place of a character's name (see [README.md, Online names](README.md#online-names)). The lobby shows the same names, so the fonts of these texts need a glyph for each character the lifebar's name fonts have: `status` (the opponent while a match opens, the players while a watched match loads), `textinput` (the name entry), `browser.account`, `browser.detail.host`, `browser.detail.member`, `room.slot.name`, `room.status`, `room.match.p1`, `room.match.p2`, `room.results.winner`, `room.results.loser`, `room.results.reason`, `room.results.next`, `room.chat.name` and `room.chat.notice`; the tournament screens' set, call, board and standings names need the same (the list is under [Tournaments](#tournaments)). Several of them also show members' tags, and `room.slot.tag` shows only tags: a tag is four digits, which the default texts put in parentheses. In screenpack files, `;` and `#` start a comment even inside double quotes, so a text that needs either character is written between backquotes (`` `%s #%s` ``). A `\n` in a screenpack text starts a new line; one that a player types in a name, lobby name, comment or chat message does not.

The default layout uses `f-6x9` and `f-4x6` for these texts. The `f-6x9` of IKEMEN GO's default screenpack draws `_` as a solid block, as it does `#`, `$`, `&`, `*`, `@`, `^`, `` ` ``, `|` and `~`, so a game whose names can have those characters needs a copy of the font with real glyphs. The engine looks for a font named in `[Lobby Info]` in the screenpack's folder (and its `font/` subfolder) before the game's `font/` folder, so a screenpack can ship its own copy of either font.

Lobby names, comments and chat can contain any character a player types. Bitmap fonts draw printable ASCII only; other characters need a TrueType font, shipped with the game rather than taken from the system. The chat's texts (`room.chat.name`, `room.chat.text`, `room.chat.notice`, `room.chat.error` and `room.chat.input`) use M PLUS 1 by default: `font/mplus1.def`, with the font file and its license (SIL Open Font License) in `font/MPLUS1`. It covers Latin, Vietnamese included, Japanese kana and 5,289 kanji. It has no Greek, Cyrillic or Hangul, no Chinese characters beyond those kanji, no right-to-left scripts and no emoji, and few symbols: no arrows, and none of ★ ♥ ♪ ○ ● □ ※ ✓ or ℃; M+ ships other weights and families (M PLUS 2, M PLUS U) with the same coverage, and only their `.ttf` files load. The engine's TrueType renderer decides which fonts work:

- It reads TrueType outlines only. A font with CFF outlines (most `.otf` files, including Noto Sans CJK) or a color emoji font (such as Noto Color Emoji) stops the game when it loads.
- It finds characters outside Unicode's Basic Multilingual Plane, such as most emoji, only when the first Unicode-platform subtable of the font's character map covers them. In most fonts that subtable covers the Basic Multilingual Plane only, so their emoji are drawn as missing characters; removing the platform 0 subtables (with fontTools, for example) makes the engine use the Windows full-repertoire subtable instead. Private-use characters (U+E000 to U+F8FF), which a game can fill with its own icons, are in the Basic Multilingual Plane.
- Each text has one font, with no fallback: a character the font lacks is drawn as the font's missing-character glyph, which in M PLUS 1 is an empty box.
- It draws characters one at a time, without shaping. Latin, Greek, Cyrillic, Chinese, Japanese and Korean come out right; scripts written right to left or with joined or reordered letters (Arabic, Hebrew, Devanagari, Thai) come out wrong.

## The screens

### Lobby search

Lobby search lists the public lobbies of the same game and build (the `game` and `build` of the server profile): lobbies with room first, then lobbies waiting for their next match (not playing, showing a result or finished), then by number of members, most first, and by name. Each row shows the lobby's name, comment, members and size, and its phase (open, in a match, finished, or full). A details panel shows the highlighted lobby's room ID, host, rules and member names. The player's own online name is shown at the top (`browser.account`).

The list keys (`browser.list.next.key`, `browser.list.previous.key`) move through the list; the menu keys move along the action menu:

| Item | Action |
|---|---|
| `join` | Joins the highlighted lobby and opens its room. |
| `search` | Refreshes the list. |
| `create` | Opens lobby settings. Confirming creates the lobby and opens its room with this player as host. |
| `code` | Asks for a room ID and joins that lobby. Private lobbies can only be joined this way. |
| `filter` | Cycles which lobbies are listed: all, open only (not full), my region (open lobbies whose host is in this player's region). The item shows the current filter. |
| `account` | Asks for a new online name (see [Online name](#online-name)). |
| `back` | Returns to the title menu. |

Private lobbies are never listed. Leaving a room returns to lobby search, which refreshes itself.

### Online name

Other players see each player under their online name (the account's display name, see [README.md, Online names](README.md#online-names)), and the fight screen shows it in place of the name of the character the player controls. A name has 2 to 16 characters, each one the lifebar's name fonts can draw. Names need not be unique: the lobby screens show each member's tag beside the name (for example `KAI (7841)`), four digits taken from the account ID that tell members with the same name apart. A name this game's lifebar cannot draw completely, chosen in a game with another lifebar, shows the character's name on the fight screen.

The first time a player opens lobby search with an account in a session, the game checks whether the account has an online name. If not, text entry asks for one (`textinput.text.firstaccount`); cancelling keeps the account without a name (lobbies show its username meanwhile), and the question comes back in the next session. The `account` item of lobby search changes the name later (`textinput.text.account`, starting from the current name).

A name with characters the lifebar cannot draw is refused with `message.namefont`, which lists them (characters outside ASCII as code points, such as U+00E9, since the message's font may lack them too); a name that is too short, or that the server refuses, shows `message.nameinvalid`. The entry then opens again with the name as typed. While the name is saved, `status.text.account` is shown; a failure on the server shows `message.namefailed` and keeps the old name. When the server does not answer in time (`lobby.accountFrames`, 35 seconds), the same message shows, although the server may still save the name. A new name shows in the next lobby joined.

### Lobby settings

Lobby settings creates a lobby (title `settings.title.text.create`) or, for the host, changes the current one (title `settings.title.text.edit`; the confirm item then shows `valuename.apply`). Up and down move through the items, left and right change the highlighted value, and confirm on the name or comment opens text entry. A line at the bottom describes the highlighted item (`settings.info.text.<item>`).

| Item | Setting | Values offered |
|---|---|---|
| `name` | Lobby name | Text, up to 24 characters. Empty uses the player's name. |
| `comment` | Comment shown under the name | Text, up to 40 characters. |
| `size` | Most members | 2 to 8 |
| `format` | How pairings are made | Queue and winner stays (the queue formats: members play in turn); round robin and bracket (the tournament formats) |
| `maxgames` | Straight wins before a winner leaves the seat; shown for winner stays only | 1, 2, 3, 4, 5, 7, 10, 15, 20, 99 |
| `rounds` | Rounds to win a match | Default, 1 to 5 |
| `time` | Round time in seconds | Default, 30, 45, 60, 90, 99, no limit |
| `teams` | Team modes allowed | Any, single only |
| `stage` | Stage choice | Select, random |
| `start` | When play begins | Auto, host |
| `interval` | Seconds the result is shown between matches | 3, 5, 8, 10, 15, 20, 30 |
| `type` | Lobby type | Public, private |
| `watch` | Spectators: how far behind the players a watched match runs | Off (nobody can watch), 1, 3, 5, 10 seconds |
| `confirm` | Creates the lobby, or applies the changes | |
| `back` | Leaves without changes | |

"Default" rounds and time use the game options of the match's player 1 (the first-listed player of the pairing, who hosts the netplay session). The value lists come from `lobby.choices` (see [Script hooks and tunables](#script-hooks-and-tunables)).

The host opens this screen from the room menu while no match is being played or shown and, in the tournament formats, while no tournament is running. The room keeps running behind it: the screen closes by itself when this player's match starts or the room closes.

### Match settings

The match settings screen comes before a quick match search (title menu item `onlinematch`, title `matchsettings.title.text.quickmatch`) and before hosting a host/join netplay game (`serverhost`, title `matchsettings.title.text.host`): the casual rules both players play by. Before a ranked search (`onlineranked`, title `matchsettings.title.text.ranked`) it shows only the `matching` and `region` items, `confirm` and `back`: whom the search may meet, as the server sets ranked rules. It is not a lobby screen, but it is drawn in the lobby settings' style, with `settings.panel`, the fonts and positions of `settings.title`, `settings.menu` and `settings.info`, and `settings.menu`'s cursor and keys; only its texts are its own (`matchsettings.*`). A screenpack that styles lobby settings styles this screen too.

| Item | Rule | Values offered |
|---|---|---|
| `rounds` | Rounds to win a match | Not set, 1 to 5 |
| `time` | Round time in seconds | Not set, 30, 45, 60, 90, 99, no limit |
| `life` | Life in percent | Not set, 50, 75, 100, 125, 150, 200 |
| `speed` | Game speed | Not set, slow 3 to fast 3 |
| `draws` | Draw games before a match ends in a draw | Not set, 0 to 3 |
| `autoguard`, `guardbreak`, `dizzy`, `redlife` | The game options of those names | Not set, off, on |
| `matching` | Ranked search only (always its first item): whom it may meet | Near my level (`valuename.matchnear`), open (`valuename.matchopen`) |
| `region` | Quick match and ranked searches (on the ranked screen right after `matching`; never on the host's screen): where the search looks first | My region first (`valuename.regionpriority`), open (`valuename.regionopen`) |
| `confirm` | Starts: hosts the game, or searches | |
| `back` | Back to the title menu | |

On the host's screen "not set" is **Default**, the host's own option, shown as `valuename.defaultvalue` (`DEFAULT (%s)`, with the option's value). On the quick match's it is **Any** (`valuename.any`): the player meets players whatever their value, and plays theirs (a rule both players leave at Any uses the host's option); players with different values never meet (see [README.md, Quick match rules](README.md#quick-match-rules)). The line at the bottom is `matchsettings.info.text.<item>`, with `matchsettings.info.text.default` (host) or `matchsettings.info.text.any` (quick match) under a rule's text. The screen remembers the last choices of each in `save/lobby.json`. Ranked searches show only `matching` and `region`: `matching` is **Near my level** (players near the player's level, the default) or **Open** (any ranked player); the server decides how near is near and may turn open matching off (see [README.md, Ranked matching scope](README.md#ranked-matching-scope)); the choice is kept in `save/lobby.json` too. Quick match and ranked searches also show `region`: **My region first** (the default: players in the player's region, then also nearby regions, then worldwide) or **Open** (worldwide from the start). The server runner sets how long each stage lasts, and may turn Open off or make every search worldwide (see [README.md, Region priority](README.md#region-priority)); the choice is kept per mode in `save/lobby.json` (`region_search`). Joining a host/join game has no screen (the host decides), nor has the command line (`-ip` and `-nakama-match` start at once, a ranked search near and every search my region first; a `-menu` path that ends on one of these items starts at once with the last choices).

An empty name hides an item; a hidden rule is not set (Any in a quick match, the host's option when hosting), and a value the player saved before it was hidden is not sent; a hidden `region` searches my region first, whatever was saved (the save is kept for when the item comes back). An empty `matchsettings.menu.itemname.confirm` turns the screen off: the items then start at once, with the host's options, as before the screen, ranked searches near the player's level and every search my region first; empty `matchsettings.menu.itemname.matching` and `matchsettings.menu.itemname.region` turn off the ranked search's screen alone. Since the default items are merged into a screenpack's menu, a screenpack that does not want the region choice sets `matchsettings.menu.itemname.region =`. Do not put a `;` in these texts: it starts an INI comment. The value lists come from `lobby.matchChoices` (see [Script hooks and tunables](#script-hooks-and-tunables)).

### Server picker

With `serverpicker.popup = 1`, choosing QUICK MATCH, RANKED MATCH, ONLINE LOBBIES or RANKINGS (`onlinematch`, `onlineranked`, `onlinelobby`, `onlinerankings`) first opens a small menu over the title menu, where the player chooses the server the mode runs on (see [README.md, Regional servers](README.md#regional-servers-the-signed-server-list)). The default, `serverpicker.popup = 0`, keeps the items as they were: they start the mode at once. The ONLINE SERVER screen changes either way (see below). It is not a lobby screen, but it is drawn from `[Lobby Info]` keys, in the lobby settings' style: the title menu behind it (inactive), `serverpicker.overlay`, the `serverpicker.panel.<name>` boxes, `serverpicker.title`, then the `serverpicker.menu` menu, the tags and `serverpicker.info`.

The menu starts with `rooms` (PLAY WITH FRIENDS: the ONLINE SERVER screen at its [friends' rooms](room/README.md)), then has one item per server, `add` (ADD SERVER) and `back` (BACK); an empty item name hides `rooms`, `add` or `back` (the cancel key still backs out). The cursor starts on the current server, below `rooms`. A server's item shows its name, and as its value (`item.value`) its region and its ping (`menu.valuename.ping`, %d: ms; `menu.valuename.noping` while it is not known). Beside it, relative to the row, `serverpicker.official` tags the game's own servers (shipped, or in the creator's signed list: their ranking is the game's) and `serverpicker.unofficial` the servers the player added (each has its own ranking). The game's servers come first, by ping, then the added ones, by name. `serverpicker.info.text.<row>` (`official`, `unofficial`, `room` for a friends' room, `rooms`, `add`, `back`) is a line about the highlighted row.

| Key | Action |
|---|---|
| `menu.next.key`, `menu.previous.key` | Move through the rows. |
| `menu.done.key` | On a server: play on it (another server becomes the chosen one; the current one stays chosen as it was, automatic included) and the mode starts. On `add`: text entry asks for the address (`textinput.text.serveraddress`), the server key (`textinput.text.serverkey`) and a name (`textinput.text.servername`, empty uses the address); a refusal shows in a message box. On `back`: back to the title menu. |
| `remove.key` | On a server the player added: asks, then removes it. A key that is also one of `menu.done.key` confirms instead. The defaults are `s` (start) and `d`. |
| `menu.cancel.key`, Esc | Back to the title menu, nothing started. |

A server with region rows (one shipped profile per region at the same address, see [README.md, Region rows of one server](README.md#regional-servers-the-signed-server-list)) has a row per region, together in shipped order and sorted by that server's ping; its value shows the row's region. Choosing another row of the current server keeps the account. The ONLINE SERVER screen asks `servers.text.switch_region` there ("Play from %s first?\nSame account and ranking.", %s: the region's name) in place of `servers.text.switch` ("Switch to %s?\nYour account there is separate from this one."), and shows `servers.text.footer` ("Name, rating and friends are separate on each server.") only when the list has two servers or more. These texts are the script's (`external/script/servers.lua`, `servers.text`), not screenpack keys: a script can change them.

`-nakama-server` and a `-menu` path that ends on the item skip the popup. The ONLINE SERVER screen (`onlineserver`), whatever `serverpicker.popup` is, shows the same OFFICIAL and UNOFFICIAL tags (drawn with `browser.list.phase`'s font, where lobby search shows a lobby's phase), ends with ADD SERVER and uses `serverpicker.remove.key` too, without the keys that confirm there (`browser.menu.done.key`): by default start picks a server there and `d` removes one, as the details of a server the player added say.

Before a ranked search on a server the player added, a message box asks once per server per run whether to go on (`serverpicker.ranked.unofficial.text`): its ranked sets count on that server's own ranking only. On such a server the RANKINGS screen shows `rankings.unofficial` (see [Rankings](#rankings)).

### Lobby room

The room shows:

- a header with the lobby name, comment, room ID, member count and a rules summary;
- eight member slots, in the order the members first joined: filled slots for members, open slots up to the lobby size, and closed slots beyond it;
- the room menu;
- the status line, or the in-game panel while a match is played, or the results panel between matches;
- the chat log;
- while a match is played, a window in which the members who do not play watch it (see [Watching a match](#watching-a-match)).

Each member slot shows the member's number, name, a host marker, a marker for this player's own slot, region (the `region` of the member's server profile, as text or a flag sprite), connection type, connection bars, record in this lobby (wins and losses), and a state badge:

| Badge | Member state |
|---|---|
| `standby` | Not ready. |
| `ready` | Ready, waiting for a turn. |
| `next` | Ready and in the next pairing. |
| `playing` | In the match being played. |
| `watching` | Watching the match being played. |

The connection type is how the member's machine is connected: wired, Wi-Fi or mobile data. Each member's game reads it from the operating system and reports it; nothing is shown when it is unknown (for example through a VPN). It describes only the link from the machine to the next device: a machine wired to a Wi-Fi extender shows wired.

The connection bars show the member's round trip to the online server, measured every few seconds by each member's game. For a member this player has played, they show instead the round trip measured over the two players' direct connection during their match (`room.slot.ping.directon`, `room.slot.ping.direct`), which is the one that matters when the two play each other again.

The room menu:

| Item | Action |
|---|---|
| `ready` | Marks this player ready, or not ready again; shows `room.menu.valuename.unready` while ready. A member stays ready after a match, so the lobby keeps rotating without anyone selecting READY again. |
| `chat` | Opens chat entry at the bottom of the room. |
| `settings` | Host only: lobby settings (see above for when it is offered). |
| `start` | Host only. In the queue formats with the start setting host, begins pairing; offered until the host has used it. In the tournament formats, starts a tournament with the members who are ready; offered whenever no tournament is running, also when the start setting is auto. |
| `chart` | The tournament chart (see [The tournament chart](#the-tournament-chart)): BRACKET in a bracket lobby, `room.menu.valuename.roundrobin` (ROUND ROBIN) in a round robin. Offered once the lobby's tournament has started, and after it has finished until the next one starts, when the server sends the chart (servers older than the chart send none, and the item is not offered). |
| `autowatch` | Switches between WATCH AUTO (`room.menu.valuename.watchauto`) and WATCH OFF (`valuename.watchoff`); see [Watching a match](#watching-a-match). The choice is kept on this machine (`save/lobby.json`) and starts as AUTO. Offered when the screenpack has a match window. |
| `watch` | Watches the match being played (see [Watching a match](#watching-a-match)): in the room's window when the screenpack has one (also with WATCH OFF, or for a match this player stopped watching), full screen otherwise. Offered to members who are not playing, once the match's fight has started, when the lobby's spectators setting is not off and the window does not show or wait for the match already. |
| `players` | Moves a cursor over the member slots; confirm opens the player menu for that member. |
| `leave` | Leaves the lobby. Cancel first moves the cursor to this item, and leaves when pressed on it. |

The player menu (`room.playermenu`) has `mute` (hides that member's chat on this machine; shows `valuename.unmute` for a muted member), `kick` (host only: removes the member, who cannot rejoin this lobby), `host` (host only: hands the host role to the member) and `back`.

#### The tournament chart

In a round robin or bracket lobby, `chart` on the room menu shows the tournament's matches:

- **Round robin:** a grid of every entrant against every other, in the order they entered; a cell shows W or L (`tournament.pools.won.text`, `lost.text`) from the row's side once that match has a result, and `pending.text` before; a match not played because an entrant left stays empty. After the cells, each row's record (`tournament.pools.record`) and place (`rank`), counted from the sets won.
- **Bracket:** single elimination, one column per round, named by `tournament.round.text` (`round` ROUND %d, then `quarters`, `semis` and `final`, counted back from the last round), with lines from each match to the next. Later rounds are empty boxes until they are drawn. A bye shows `tournament.bracket.bye.text`; the match being played is drawn as `tournament.bracket.live`, the player's own matches as `self`, the winner's name with `winner` and the loser's with `loser`.

The chart uses the tournament screens' chart elements (`tournament.bracket.*` for the bracket, `tournament.pools.*` for the grid: window, margin, size, spacing, boxes, lines, texts and `empty`), so a screenpack that styles the tournament bracket styles the room's too; only the title, status line, hint and panels are the room's (`room.chart`). Up and down (the room menu's `next.key` and `previous.key`) step through the boxes or the cells, going on to the next column at the end of one; `tournament.bracket.left.key` and `right.key` follow the bracket (left and right in the grid). A held key repeats. Confirm or cancel goes back to the room. The chart follows the lobby as it plays, and the room keeps running behind it: the screen closes by itself when this player's match starts or the room closes.

#### What the room shows before, during and between matches

| Lobby phase | The room shows |
|---|---|
| Before a match (waiting) | The status line says what the lobby waits for: `room.status.text.waithost` (the host has not started play), `notready` (this player is not ready), `waiting` (this player is ready; not enough other members are), `waitall` (a tournament that starts when everyone is ready), or `waitentrant` (a tournament match waits for the named entrant to ready up). |
| In game (playing) | The in-game panel (`room.match`): both players' names, the time since the match started, the round trip over the players' direct connection once they have measured it and whether that connection runs directly or through the server's relay and, in winner stays, the champion's streak. The badges show who is playing, who is watching and, in the queue formats, who plays next. |
| Between matches (results) | The results panel (`room.results`) for the lobby's interval: the winner and loser, or "no contest" and why; the next pairing when it is known; a countdown. The status line shows `room.status.text.results` when a next pairing is known and otherwise what the lobby waits for. |
| Tournament over (finished) | The status line shows `room.status.text.finished` with the winner, or `finishedtie` with the entrants who share the most wins in a round robin. The results panel of the final match uses `room.results.title.text.finished` as its title. The end of a tournament sets every member not ready: members ready up again for the next one. |

The two players of a pairing leave the room for their match. A full-screen message shows while the direct connection opens (`status.text.pairing`) and while the session starts (`status.text.session`); Esc or the title menu's cancel key (`[Title Info]` `menu.cancel.key`) backs out, which ends the match as cancelled, returns both players to the room and marks this player not ready. If the connection cannot be opened, or the two games cannot start a session together (for example because their content differs), every member sees the match end without a winner; in the queue formats the lobby does not pair those two players again, and a tournament tries the match once more before moving on. Otherwise both players go through character select, stage select (when the lobby's stage setting is select), the versus screen, the fight and, if the screenpack enables it for versus matches, the victory screen, and then return to the room. The winner is reported to the lobby. A draw ends the match without a winner; so does an interrupted match (a player backing out at character select, quitting or losing the connection), which also marks both players not ready.

#### Watching a match

Members who do not play watch the match being played on their own machine, from the players' own inputs, as the players see it but a few seconds behind them (the lobby's spectators setting).

**In the room's window.** When the screenpack has a match window (`room.watch.window`, on by default), the match plays inside it while the room goes on around it: the chat, the room menu, the player menu and the member list keep working, and the room keeps showing the lobby's state. While the window shows a match or waits for one, the room uses its watching layout: the members in `room.watching.slots` (by default one column left of the window) and the room menu as a bar (`room.watching.menu`, moved with its own `next` and `previous` keys, left and right by default; confirm and cancel are `room.menu`'s). With WATCH AUTO (the default) this starts on its own: as soon as a match is played that this player is not in and the lobby's spectators setting is not off, the window shows `room.watch.text.text.waiting` with the players' names until the match's first seconds have arrived, then the fight loads (`text.loading`) and plays in the window, at `room.watch.volume` percent of the usual volume for its music and sounds. Nothing else of the fight changes: the players' characters, palettes, team modes and stage, without the versus, victory and results screens. The members' badges show this player as watching. While the match plays, the window can show how it arrives (`room.watch.transport`): `P2P` when it comes straight from the host over a direct connection, which the game tries first, or `SERVER` when the lobby relays it. Holding a button does not fast-forward the match, and Esc does not stop it (Esc cancels chat entry, as in the room).

Watching in the window ends when the match ends, when WATCH is switched to OFF, when this player's own match comes up (it starts at once), and before anything that leaves the room's screen (lobby settings, LEAVE, a message that the lobby closed); that then follows. A match that ended, was stopped or could not be watched is not started again by WATCH AUTO; WATCH starts it again in the window. With WATCH OFF, matches are only watched with WATCH. The results panel is not drawn while this player still watches the match that produced it, so it does not tell the result before the window shows it.

**With a border.** With a configured border (`[Video] Border`) the match plays in the border's game rect, at the size a fight has, and the room goes in the strips beside it: see [Lobby room with a border](#lobby-room-with-a-border).

**Full screen.** With no window (`room.watch.window = 0, 0, 0, 0`), WATCH plays the match full screen. The full-screen message `status.text.watching` shows the two players' names while the match's first seconds arrive; Esc or the lobby search menu's cancel key (`browser.menu.cancel.key`) stops waiting. Then the fight loads and plays; Esc stops watching. The fight ends without the victory and results screens, and the room returns.

In both cases, the game opens a direct connection to the match's host as soon as it waits for the match (in the window, from the moment the players' stream starts), so the match comes straight from the host where a direct connection can be made, and the lobby's relay is the fallback; the connection closes when watching or waiting ends. A member who starts watching after the match began receives the match from its start and plays it at four times the speed until it has caught up with what has arrived; the room's clocks (the match time, the results countdown) keep to real time meanwhile. If the players' inputs stop arriving for 20 seconds plus the spectators setting (a stalled connection), watching ends. A member who is ready keeps their turn while watching: when their match comes up, watching ends and the match starts.

Watching needs the same game content as the players': the same engine version, screenpack, fight screen and roster. A member whose content or settings differ from the players' gets `message.watchcontent`; a match that cannot be watched for another reason (it ended, or its stream was withdrawn, before watching could start) gets `message.watchfailed`.

#### Chat

Chat entry opens at the bottom of the room: typing adds text, the textinput keys edit it (`textinput.truncate.keycode` deletes a character, `textinput.trim.keycode` clears the text, `textinput.paste.keycode` pastes), `textinput.confirm.keycode` sends and Esc cancels. A message has at most 80 characters, and the server accepts one message per half second from each member. The log shows the last `room.chat.lines` rows; long messages wrap inside the chat box. Besides messages, the log shows notices (a member joined, left, was removed or became host; the host changed the settings or started the lobby) and errors (for example "Slow down", or a connection that failed).

## How the lobby elements are configured

### Coordinates

All lobby positions, offsets and boxes use `[Lobby Info]` `localcoord` (320, 240 by default); an individual text or sprite may still set its own `localcoord`, as in other sections. A screenpack that restyles the lobby for another resolution sets `localcoord` and then positions every element it uses.

Things that repeat have a position and a spacing: list rows (`browser.list.pos`, `browser.list.spacing`), member slots (`room.slot.pos`, `room.slot.spacing`), chat lines (`room.chat.pos`, `room.chat.spacing`). The parts of a row, slot or line are placed with an `offset` relative to that position. Panels that show one thing (the lobby details, the in-game panel, the results panel) have a `pos`, and their parts are placed relative to it the same way. Titles, counters, the room header, status lines and `panel.<name>` boxes use screen coordinates.

### Element types

- **Text**: the usual text keys of other screens (`font`, `offset`, `text`, `scale`, `layerno`, `window`, `localcoord` and so on). The third `font` value is the alignment: 1 left, 0 centered, -1 right. A text that receives values uses `printf` patterns; the key tables below list them (`%s` a name or text, `%d` a number). A text left empty is not drawn, so a screenpack hides a text by setting its `text` to nothing (in an element, this hides only the text part); only the chat's message and error lines are drawn as they arrive.
- **Sprite or animation**: `anim` (an action of the screenpack's animations) or `spr` (group, index), with `offset` and the usual sprite keys.
- **Box**: a filled rectangle. `visible` (nothing is drawn unless 1), `coords` (x1, y1, x2, y2 relative to what owns the box), `col` (r, g, b), `alpha` (source, destination, as for other screenpack boxes such as `boxbg`), `layerno` and `localcoord`.
- **Element**: a box, a sprite or animation, and a text that share one `offset`; the box's `coords` are relative to that offset. Any of the three can be left out. The box is drawn first, then the sprite, then the text. List rows, slot backgrounds, the slot cursor, the host and self markers, badges and the backgrounds of the in-game and results panels are elements, so each can be a plain box, a sprite, a text, or a combination.
- **Menu**: the menu keys used by other screens (`pos`, `item.*`, `item.active.*`, `item.value.*`, `item.spacing`, `boxcursor.*`, `boxbg.*`, `window.visibleitems`, `arrow.*`, `next.key`, `previous.key`, `done.key`, `cancel.key`, `itemname.<item>`, `valuename.<value>`). Lobby settings also uses `add.key` and `subtract.key`. `item.spacing` sets the direction: `0, 15` stacks items vertically, `50, 0` lays them out in a row.
- **Text map**: several texts of one element, chosen by a key: `<element>.text.<key>`.
- **Fade, sound, key**: as in other sections: `fadein.*` and `fadeout.*` take the usual fade keys (`time`, `col`, `anim`, `snd`); a sound is `group, index` in the screenpack's sound file (-1 for none); menu keys are button names (`U`, `D`, `L`, `R`, `a`, `b`, `c`, `x`, `y`, `z`, `s`, `m`), and `keycode` values are keyboard key names (`RETURN`, `BACKSPACE`).

Menu items appear in the order the screenpack lists them, followed by any default items it does not list. An item whose `itemname` is set to nothing is hidden. Hiding `ready` or the settings `confirm` item removes the only way to ready up or to create a lobby; without `leave` or `back`, the cancel key still leaves the screen.

## Key reference

### General

| Key | Type | Meaning |
|---|---|---|
| `localcoord` | | Coordinate space of the lobby screens. |
| `fadein.*`, `fadeout.*` | fade | Fade in when lobby search or the room opens and after a match; fade out when lobby search closes. |
| `cursor.move.snd`, `cursor.done.snd`, `cancel.snd` | sound | Menu sounds. |
| `event.<event>.snd` | sound | `join` (a member joined), `leave` (a member left or was removed), `ready` (this player readied up), `chat` (a message from another member), `match` (this player's match is starting), `error`. |
| `status` | text | Full-screen message while waiting on the server or the other player. |
| `status.text.<key>` | text map | `connecting`, `searching`, `creating`, `finding` (looking up a room ID), `joining`, `pairing` (%s: the opponent), `session` (%s: the opponent), `account` (saving the online name), `watching` (%s, %s: the two players, while watching waits for the match), `rankings` (loading a page of the RANKINGS screen), `tournaments`, `tournament`, `tournamentsend`, `tournamentsetup` (see [Tournaments](#tournaments)). |
| `status.overlay.col`, `status.overlay.alpha` | | Overlay drawn under the message. |
| `textinput` | text | Text entry for the lobby name, comment, room ID and online name, for a server the player adds, and for the tournament screens. |
| `textinput.text.<key>` | text map | Prompts: `name`, `comment`, `code`, `account` (a new online name), `firstaccount` (the online name, on the first visit), `serveraddress`, `serverkey`, `servername` (ADD SERVER, see [Server picker](#server-picker)), `roomname`, `roomcode` (friends' rooms), `relaytoken` (a community's own relay, COMMUNITY RELAY on the ONLINE SERVER screen: the token shows as stars), and the tournament screens' `entrant`, `setupname` (renaming a setup), `setupjoin` (the setup's name on USE AS SETUP), `tournamentname`. |
| `textinput.overlay.col`, `textinput.overlay.alpha` | | Overlay drawn under the text entry. |
| `textinput.confirm.keycode`, `.trim.keycode`, `.truncate.keycode`, `.paste.keycode` | key | Confirm, clear, delete a character, paste. Also used by chat. |
| `valuename.<value>` | | Display names; see [Value names](#value-names). |
| `message.<key>` | | Texts shown in a message box: `nameinvalid`, `namefont` (%s: the characters the lifebar cannot draw), `namefailed` (see [Online name](#online-name)), `watchfailed`, `watchcontent` (see [Watching a match](#watching-a-match)), and the tournament sign-up messages (see [Tournaments](#tournaments)). |

### Value names

`valuename.<value>` names the values shown in lobby settings, lobby search and the room:

| Keys | Used for |
|---|---|
| `queue`, `winner_stays_on`, `round_robin`, `bracket` | Formats. |
| `public`, `private` | Lobby type. |
| `auto`, `host` | Start setting. |
| `any`, `single` | Teams setting. |
| `select`, `random` | Stage setting. |
| `default` | Rounds or time left to player 1's game options. |
| `infinite` | Round time without a limit. |
| `none` | An empty comment. |
| `all`, `open`, `region` | Lobby search filters. |
| `apply` | The confirm item while editing an existing lobby. |
| `off` | Spectators off. |
| `size`, `maxgames`, `rounds`, `time`, `interval`, `watch` | Setting values (%d). |
| `on`, `off`, `life` (%d), `normal`, `slow` (%d), `fast` (%d), `draws` (%d) | Match settings values: on/off rules, life in percent, game speed, draw games. |
| `matchnear`, `matchopen` | The ranked search's matching values (NEAR MY LEVEL, OPEN). `open` is another value: the lobby search's filter. |
| `regionpriority`, `regionopen` | The region values of quick match and ranked searches (MY REGION FIRST, OPEN). |
| `defaultvalue` | A match setting left to the host's own option, with its value (%s). |
| `streak_rule` (%d), `rounds_rule` (%d), `time_rule` (%d), `infinite_rule`, `single_rule`, `random_rule`, `private_rule`, `nowatch_rule`, `separator` | Parts of the rules summary. |

The rules summary is the format's name (with `streak_rule` added for winner stays), followed by `rounds_rule` when rounds are set, `time_rule` or `infinite_rule` when the round time is set, and `single_rule`, `random_rule`, `private_rule` and `nowatch_rule` (spectators off) when those settings apply. The room header joins the parts with `separator` and a space (for example `WINNER STAYS (3), FIRST TO 2, 99 SEC`); the lobby search details put each part on its own line. `separator` and a space also join the names in `room.status.text.finishedtie`.

### Lobby search

| Key | Type | Meaning |
|---|---|---|
| `browser.panel.<name>` | box | Boxes drawn behind the screen in name order, in screen coordinates. |
| `browser.title` | text | Screen title. |
| `browser.count` | text | Number of lobbies listed (%d). |
| `browser.account` | text | This player's online name (%s). |
| `browser.menu` | menu | Items `join`, `search`, `create`, `code`, `filter`, `account`, `back`. `item.value` shows the current filter under `filter`. |
| `browser.list.pos`, `browser.list.spacing` | | First row, and the step from one row to the next. |
| `browser.list.visibleitems` | | Rows shown at once. |
| `browser.list.next.key`, `browser.list.previous.key` | | Keys that move through the list. |
| `browser.list.box` | box | Behind the whole list, relative to `browser.list.pos`. |
| `browser.list.header` | text | Column headings, in screen coordinates. Not shown by default. |
| `browser.list.row`, `browser.list.active` | element | Behind each row, and behind the highlighted row instead. |
| `browser.list.name`, `browser.list.comment` | text | Lobby name and comment (%s), cut off at the row box when it is visible. |
| `browser.list.players` | text | Members and size (%d, %d). |
| `browser.list.phase.text.<phase>` | text map | `waiting`, `playing`, `results`, `finished`; `full` replaces them while the lobby is full. |
| `browser.list.format` | text | Format name (%s). Not shown by default. |
| `browser.list.code` | text | Room ID (%s). Not shown by default. |
| `browser.list.host` | text | Host name and tag (%s, %s). Not shown by default. |
| `browser.list.empty` | text | Shown when no lobby is listed, relative to `browser.list.pos`. |
| `browser.list.arrow.up`, `browser.list.arrow.down` | sprite | Shown when more rows are above or below, in screen coordinates. |
| `browser.detail.pos` | | Position of the details panel. |
| `browser.detail.box` | box | Behind the details; its parts are cut off at the box when it is visible. |
| `browser.detail.name`, `browser.detail.comment` | text | Lobby name and comment (%s). |
| `browser.detail.code`, `browser.detail.host`, `browser.detail.rules` | text | Room ID (%s), host name and tag (%s, %s), rules summary (%s). |
| `browser.detail.member`, `browser.detail.member.spacing` | text | One line per member: name and tag (%s, %s), each `spacing` below the last. |

### Lobby settings

| Key | Type | Meaning |
|---|---|---|
| `settings.panel.<name>` | box | Boxes drawn behind the screen, in screen coordinates. |
| `settings.title.text.create`, `settings.title.text.edit` | text map | Title when creating and when editing. |
| `settings.menu` | menu | Items as listed under [Lobby settings](#lobby-settings); `item.value` shows each value; `add.key` and `subtract.key` change it. |
| `settings.info.text.<item>` | text map | Description of the highlighted item. |

### Match settings

| Key | Type | Meaning |
|---|---|---|
| `matchsettings.title.text.host`, `matchsettings.title.text.quickmatch`, `matchsettings.title.text.ranked` | text | Title before hosting, before a quick match search and before a ranked search, drawn with `settings.title`'s font. |
| `matchsettings.menu.itemname.<item>` | | Items as listed under [Match settings](#match-settings), in the lobby settings' menu style (`settings.menu`). An empty `confirm` turns the screen off. |
| `matchsettings.info.text.<item>` | | Description of the highlighted item, drawn with `settings.info`'s font. |
| `matchsettings.info.text.default`, `matchsettings.info.text.any` | | Under a rule's description: what not set means on the host's screen and on the quick match's. |

### Server picker

| Key | Type | Meaning |
|---|---|---|
| `serverpicker.popup` | | 1: the popup before `onlinematch`, `onlineranked`, `onlinelobby` and `onlinerankings`. 0 (default): no popup. |
| `serverpicker.overlay.col`, `serverpicker.overlay.alpha` | | Drawn over the title menu, under the panels. |
| `serverpicker.panel.<name>` | box | Boxes drawn behind the popup in name order, in screen coordinates. |
| `serverpicker.title` | text | The popup's title, in screen coordinates. Default `CHOOSE A SERVER`. |
| `serverpicker.menu` | menu | `rooms`, one item per server, then `add` and `back` (`itemname.rooms`, `itemname.add`, `itemname.back`; empty hides them). `item.value` shows the region and the ping; `valuename.ping` (%d: ms) and `valuename.noping` are the ping. Keys `next.key`, `previous.key`, `done.key`, `cancel.key`. |
| `serverpicker.official`, `serverpicker.unofficial` | text | The tags of the game's own servers and of the servers the player added, relative to the row. Defaults `OFFICIAL` and `UNOFFICIAL`. |
| `serverpicker.info.text.<row>` | text map | A line about the highlighted row: `official`, `unofficial`, `add`, `back`. |
| `serverpicker.remove.key` | | Removes the highlighted server the player added, after a question (default `s, d`). A key that is also a confirm key confirms instead: one of `menu.done.key` here, of `browser.menu.done.key` on the ONLINE SERVER screen, which uses this key too. |
| `serverpicker.cursor.move.snd`, `serverpicker.cursor.done.snd`, `serverpicker.cancel.snd` | sound | The popup's sounds. |
| `serverpicker.ranked.unofficial.text` | | The yes/no message before a ranked search on a server the player added, once per server per run. |

### Lobby room: header and menus

| Key | Type | Meaning |
|---|---|---|
| `room.panel.<name>` | box | Boxes drawn behind the room in name order, in screen coordinates. |
| `room.title` | text | Lobby name (%s). |
| `room.comment` | text | Comment (%s). |
| `room.code` | text | Room ID (%s). |
| `room.count` | text | Members and size (%d, %d). |
| `room.rules` | text | Rules summary (%s). |
| `room.menu` | menu | Items `ready`, `chat`, `settings`, `start`, `chart`, `autowatch`, `watch`, `players`, `leave`; `valuename.unready`, `valuename.watchauto`, `valuename.watchoff` (what `autowatch` shows), `valuename.roundrobin` (what `chart` shows in a round robin lobby; empty: the item's own name). |
| `room.playermenu` | menu | Items `mute`, `kick`, `host`, `back`; `valuename.unmute`. Drawn in place of the room menu. |

### Lobby room: tournament chart and select title

The chart screen (`chart` on the room menu, see [The tournament chart](#the-tournament-chart)). Everything inside the chart is drawn with `tournament.bracket.*` and `tournament.pools.*`; these are the screen's own elements.

| Key | Type | Meaning |
|---|---|---|
| `room.chart.panel.<name>` | box | Boxes drawn behind the chart in name order, in screen coordinates (none by default). |
| `room.chart.title.text.<key>` | text map | The screen's title: `bracket` (BRACKET), `roundrobin` (ROUND ROBIN). |
| `room.chart.status.text.<key>` | text map | Where the tournament is: `bracket` (%s: the current round's name), `roundrobin` (%d, %d: the match being played or due, the number of matches; MATCH %d OF %d), `finished` (FINISHED). |
| `room.chart.hint` | text | A line for the keys (empty by default). |
| `room.selecttitle.text.<key>` | text map | The character select title of a tournament lobby's match, in place of `[Select Info]`'s `title.text.netplaylobby`: `bracket` (%s: the round's name, as the chart's column, `QUARTER-FINALS`), `roundrobin` (%d, %d: the match and the number of matches). Drawn with the select screen's title font; a title too wide for the screen is drawn smaller. Empty: the usual title. |

### Lobby room: member slots

| Key | Type | Meaning |
|---|---|---|
| `room.slot.pos`, `room.slot.spacing`, `room.slot.columns` | | Slot layout. Slots fill `columns` columns row by row; the x spacing separates columns and the y spacing separates rows. |
| `room.slot.bg.<kind>` | element | Behind each slot: `member`, `self` (this player's slot), `empty`, `closed`. Each kind has its own defaults, so a screenpack that restyles `member` restyles `self` too. |
| `room.slot.cursor` | element | Over the slot chosen with PLAYERS. |
| `room.slot.number` | text | Slot number (%d). |
| `room.slot.name` | text | Member name (%s; the tag follows as a second %s for a screenpack that wants both in one text). |
| `room.slot.tag` | text | The member's tag (%s), by default under the name. |
| `room.slot.empty`, `room.slot.closed` | text | Open slot, and slot beyond the lobby size. |
| `room.slot.host` | element | On the host's slot. |
| `room.slot.self` | element | On this player's slot. Not shown by default. |
| `room.slot.region` | text | Region (%s), when no flag is set for it. |
| `room.slot.connection.<type>` | element | Connection type: `wired`, `wifi`, `mobile`. Nothing is drawn when the type is unknown. |
| `room.slot.flag.<region>` | sprite | Flag for a region, keyed in lower case (for example `room.slot.flag.us.spr`). |
| `room.slot.record` | text | Wins and losses in this lobby (%d, %d). |
| `room.slot.badge.<state>` | element | `standby`, `ready`, `next`, `playing`, `watching`. |
| `room.slot.ping.*` | | Connection bars; see below. |

Connection bars:

| Key | Meaning |
|---|---|
| `room.slot.ping.thresholds` | The highest round trips (milliseconds) that still light 4, 3, 2 and 1 bars; a slower connection lights none. |
| `room.slot.ping.bars` | Number of bars. |
| `room.slot.ping.offset`, `room.slot.ping.spacing` | First bar, relative to the slot, and the step to the next bar. |
| `room.slot.ping.grow` | How much each further bar grows: x to the right, y upwards. |
| `room.slot.ping.on`, `room.slot.ping.off` | Boxes for lit and unlit bars. |
| `room.slot.ping.level.<n>` | Sprite or animation shown instead of the bars when n bars are lit (0 to `bars`). |
| `room.slot.ping.text` | Round trip in milliseconds (%d). Not shown by default. |
| `room.slot.ping.unknown` | Text shown before the member's first measurement. |
| `room.slot.ping.directon` | Box for lit bars when the round trip was measured over the players' direct connection; `on` is used when it is not visible. |
| `room.slot.ping.direct` | Element drawn with a direct round trip; its text receives the round trip (%d). Shows `P2P` by default. |

### Lobby room: status line, in-game panel and results panel

| Key | Type | Meaning |
|---|---|---|
| `room.status.text.<status>` | text map | Status line: `waiting`, `notready`, `waithost`, `waitall`, `waitentrant` (%s), `results` (%d seconds), `finished` (%s: the tournament winner), `finishedtie` (%s: the round-robin entrants who share the most wins, joined with `valuename.separator`). `kicked` and `closed` are shown in a message box when the room closes. |
| `room.match.pos` | | Position of the in-game panel. |
| `room.match.bg` | element | Panel background. |
| `room.match.title`, `room.match.vs` | text | Fixed texts. |
| `room.match.p1`, `room.match.p2` | text | Player names (%s). |
| `room.match.time` | text | Time since the match started (%d minutes, %02d seconds). |
| `room.match.streak` | text | Winner stays: the champion's straight wins and name (%d, %s). |
| `room.match.link.*` | | The players' round trip over their direct connection, once measured: the keys of the connection bars (`thresholds`, `bars`, `offset`, `spacing`, `grow`, `on`, `off`, `directon`, `direct`, `level.<n>`, `text`, `unknown`), relative to `room.match.pos`. By default, bars and `%d MS`. |
| `room.match.route.text.<key>` | text map | What the players' connection runs over, once their games report it (games and servers with the connection telemetry): `direct` when it runs directly between them, `relay` when it goes through the server's relay, which adds delay. By default `DIRECT` or `RELAY` beside the round trip. |
| `room.results.pos` | | Position of the results panel. |
| `room.results.bg` | element | Panel background. |
| `room.results.title.text.<key>` | text map | `win`, `nocontest`, `finished` (the final of a tournament). |
| `room.results.winner`, `room.results.loser` | text | Names (%s). |
| `room.results.streak` | text | The winner's straight wins (%d), from 2 on. |
| `room.results.reason.text.<reason>` | text map | Why a match had no winner, with both players' names (%s, %s): `draw`, `p2p` and `session_failed` (the players could not connect or start a session), `cancel`, `aborted` (the session broke off after it started), `left` (a player left the lobby), `timeout`; `default` for any other reason. |
| `room.results.next` | text | The next pairing (%s, %s). |
| `room.results.timer` | text | Seconds until the next match (%d). |

### Lobby room: chat

| Key | Type | Meaning |
|---|---|---|
| `room.chat.pos`, `room.chat.spacing`, `room.chat.lines` | | First log line, the step to the next line, and the number of lines shown. |
| `room.chat.box` | box | Behind the log, relative to `room.chat.pos`. Long lines wrap 4 units inside its right edge (300 units from `room.chat.pos` when the box is not visible). |
| `room.chat.name` | text | Sender's name and tag (%s, %s); the message text starts after it. |
| `room.chat.text` | text | Message text; its x offset is the gap after the name. |
| `room.chat.notice.text.<notice>` | text map | `joined`, `left`, `host`, `kicked`, `settings`, `start`; %s and %s are the member's name and tag (for `settings` and `start`, the host's). |
| `room.chat.error` | text | Errors from the server and failed connections. |
| `room.chat.input` | text | Chat entry (%s: the text typed so far), relative to `room.chat.pos`. |
| `room.chat.input.box` | box | Behind the chat entry, relative to its offset. |

### Lobby room: match window and watching layout

The match window and the room's layout while the window shows a match or waits for one (see [Watching a match](#watching-a-match)). The window is in `[Lobby Info]` coordinates like everything else; the game converts it to screen pixels, so the same screenpack gives a bigger window on a bigger game resolution: the default (160 by 120 units in a 320x240 lobby) is half the screen, 320x240 pixels at 640x480. A window with the screen's aspect ratio shows a 4:3 stage without bars. The engine draws only the fight inside the window, not the screenpack's border (`[Video] Border`). With a configured border the room uses [its own layout](#lobby-room-with-a-border) instead, and the match plays in the border's game rect.

| Key | Type | Meaning |
|---|---|---|
| `room.watch.window` | | x, y, width, height of the window. `0, 0, 0, 0`: no window; WATCH then watches full screen and `autowatch` is not offered. |
| `room.watch.frame`, `room.watch.bg` | box | Drawn behind the window, frame first, relative to its x, y. |
| `room.watch.text.text.<key>` | text map | Shown in the window, offset from its x, y: `waiting` (%s, %s: the players) until the match's stream can play, `loading` (%s, %s) behind the fight while it loads. |
| `room.watch.transport.text.<key>` | text map | How the watched match arrives, offset from the window's x, y, while it plays: `p2p` (straight from the host) or `server` (relayed by the lobby). |
| `room.watch.volume` | | Volume of the watched match's music and sounds, percent (default 50). |
| `room.watching.slots.*` | | The member slots while the window shows a match or waits for one: every key of `room.slot` (`pos`, `spacing`, `columns`, `bg`, `cursor`, `name`, `badge`, `ping`, ...). Keys it does not set are not taken from `room.slot`. |
| `room.watching.menu.pos`, `room.watching.menu.spacing` | | The room menu as a bar: the first item's position, and the gap between items. Each item is as wide as its text. |
| `room.watching.menu.box` | box | Behind the bar, relative to its pos. |
| `room.watching.menu.item`, `room.watching.menu.active` | text | Items, and the highlighted item. |
| `room.watching.menu.cursor` | box | Behind the highlighted item, relative to its position; its right edge is widened by the item's width. |
| `room.watching.menu.next.key`, `room.watching.menu.previous.key` | | Keys that move along the bar (default `R` and `L`). |

The rest of the room (header, panels, status line, in-game panel, chat) keeps its usual layout, so a screenpack places those around the window too. While the match plays, the room is drawn behind the window (the background, the window's frame and its texts) and around it (everything else): elements that overlap the window are drawn over the match.

### Lobby room with a border

With a configured border (`[Video] Border`: the game drawn at its own resolution in the middle of a bigger 16:9 screen, with the border picture around it), the room uses `room.bordered.*` instead of `room.*`. The room's elements go in the side strips left and right of the game rect, and a watched match plays in the game rect itself, at the size a fight has, instead of in a smaller window: the engine's `setWatchWindowGame` replaces `setWatchWindow`, and the border picture and the screenpack's `[Border]` layers stay drawn around the match. The room uses this layout for the whole time it is shown, watching or not, so that it never jumps between two layouts. It is used when:

- a border is configured (Lua `borderEnabled()`);
- `room.bordered.enabled = 1`;
- both strips are at least `room.bordered.minstrip` units wide (Lua `borderStrips` returns a layout).

Otherwise the room keeps `room.*` and its match window as without a border; with a border it then draws over the whole screen, where that window is placed, the whole time it is shown, so that it does not move when a match is watched. Keys `room.bordered.*` does not set are not taken from `room.*`; the built-in defaults are complete.

**Coordinates.** `room.bordered.*` has its own `localcoord`, `1920, 1080` by default: one unit is one pixel of a 1920x1080 border and half a pixel of a 960x540 one, so the same numbers work in every 16:9 border. Positions are relative to an anchor, because the strips move with the preset: a 1280x960 game in 1920x1080 (or 640x480 in 960x540, 2560x1920 in 3840x2160) leaves strips 320 units wide, and a game as tall as the screen (960x720 in 1280x720, 1920x1440 in 2560x1440) 240 units. Each strip holds a column `room.bordered.column.width` units wide (224 by default), centered in it. `room.bordered.anchor.<element>` puts an element in a column or in the game rect:

| Anchor | Origin of the element's `pos`, `offset` and box coords |
|---|---|
| `left`, `right` | The top left of the left or right column (y is from the top of the screen). |
| `game` | The centre of the game rect. Use it only for elements that are not drawn while a match plays there (`results`, `idle`). |

The room draws over the whole screen in this layout (the engine's `setPresentationSurface("canvas")`), over the border picture, which shows in the game rect while no match plays there; `[LobbyBgDef]` is not drawn in it (the border picture is the room's background). The screens the room opens (character select and the fight of the player's own match, lobby settings, messages, full-screen watching) draw in the game rect as everywhere else with a border.

Bitmap fonts need even scales (`.scale = 2, 2`): at 960x540 a unit is half a pixel, and an odd scale would give uneven glyph columns. With scale 2, `f-6x9` fits about 16 characters in a 224-unit column and `f-4x6` about 22; `\n` breaks a text's line.

| Key | Type | Meaning |
|---|---|---|
| `room.bordered.enabled` | | 1 (default): the room uses this layout with a border; 0: it keeps `room.*`. |
| `room.bordered.localcoord` | | Coordinate space of every `room.bordered` element (default `1920, 1080`). An element may still set its own. |
| `room.bordered.minstrip` | | The narrowest strip, in units, the layout is used with (default 240). With a narrower strip (a game almost as wide as the border) the room keeps `room.*`. |
| `room.bordered.column.width` | | Width of the column in each strip, centered in it (default 224). |
| `room.bordered.column.box` | box | Drawn behind each column, relative to its top left (default: black, `0, 16, 224, 1064`). |
| `room.bordered.anchor.<element>` | | `left`, `right` or `game` for `title`, `comment`, `code`, `count`, `rules`, `slot` and `status` (default `left`), `menu`, `playermenu`, `match`, `chat`, `transport` (`watch.transport`) and `focus` (`watch.focus.bar`, `hint` and `tip`) (default `right`), and `results` (default `game`). |
| `room.bordered.idle` | element | Drawn in the game rect, from its centre, while it shows no match (behind the results panel). Nothing by default: the border picture shows there. |
| `room.bordered.title`, `room.bordered.comment`, `room.bordered.code`, `room.bordered.count`, `room.bordered.rules` | text | The header, as `room.title` and the rest. |
| `room.bordered.menu.*`, `room.bordered.playermenu.*` | | The room menu and the player menu, as `room.menu` and `room.playermenu`: vertical menus with every key of their own, item and value names included (`itemname.<item>`, `valuename.<value>`, `next.key`, `previous.key`, `done.key`, `cancel.key`). Up and down move them. |
| `room.bordered.slot.*` | | The member slots: every key of `room.slot`. By default eight rows of three lines in the left column. |
| `room.bordered.status.*` | text map | The status line, as `room.status` (default: the foot of the left column, shorter texts on two lines). |
| `room.bordered.match.*` | | The in-game panel, as `room.match`. |
| `room.bordered.results.*` | | The between-matches panel, as `room.results` (default: in the game rect, where no match plays between matches). |
| `room.bordered.chat.*` | | The chat log and entry, as `room.chat` (default: 15 lines in the right column). |
| `room.bordered.watch.window` | | Not used: the watched match always plays in the game rect. |
| `room.bordered.watch.frame`, `room.bordered.watch.bg` | box | Drawn behind the match: coords x1, y1 from the game rect's top left, and x2, y2 added to its right and bottom edges (`-4, -4, 3, 3` is 4 units outside the rect; `0, 0, -1, -1` the rect itself). `frame` (and `watch.focus.cursor` and `watch.focus.frame`, which replace it while the match is selected) is drawn as a frame: only its part outside the game rect, so the border picture shows inside it while the room waits for the match. `bg` fills the whole box. The engine draws the game rect black behind the match, so `bg` is off by default. |
| `room.bordered.watch.text` | text map | `waiting` and `loading` as `room.watch.text`, from the game rect's centre. |
| `room.bordered.watch.transport` | text map | As `room.watch.transport`, from the column of `anchor.transport`. |
| `room.bordered.watch.volume` | | As `room.watch.volume` (default 50). |
| `room.bordered.watch.focus.*` | | Selecting the match, as `room.watch.focus`: `cursor` and `frame` with coords as `watch.frame`; `bar`, `hint` and `tip` from the column of `anchor.focus`. The menu is right of the game by default, so `enter.key` is `L` and `leave.key` is `R`; up and down keep moving the menu. |

`lobby.lua` reads the strips from the engine: `borderStrips(1920, 1080, column.width, minstrip)` returns the game rect, the strips and the columns in those units (nil when the layout is off), and `borderConfiguredGameRect()` the game rect in screen pixels, which stays the configured rect while a match plays in it.

### Rankings

The RANKINGS screen (title menu item `onlinerankings`, see [README.md, Rankings](README.md#rankings)) lists a page of the game's ranked leaderboard, best first, and the player's own row under it. It is drawn from these `[Lobby Info]` keys, over `[LobbyBgDef]`, with the lobby's `localcoord`, fades, sounds and `status` texts (`status.text.rankings` while a page loads). Its names are players' online names, so `rankings.list.name` needs a font that has every character the lifebar's name fonts have (see [Fonts](#fonts)), and so does `rankings.list.title` for the titles the server's creator names. Confirm, cancel (the lobby search menu's keys) and Esc go back.

| Key | Type | Meaning |
|---|---|---|
| `rankings.panel.<name>` | box | Boxes drawn behind the screen in name order, in screen coordinates. |
| `rankings.title` | text | Screen title. |
| `rankings.page` | text | Page number (%d). |
| `rankings.hint` | text | A line about the keys. |
| `rankings.unofficial` | text | On a server the player added (an unofficial server): its ranking is that server's own (%s: its name), in screen coordinates. Default `UNOFFICIAL: RANKING OF %s ONLY`, top right. Not drawn on the game's own servers. |
| `rankings.list.pos`, `rankings.list.spacing` | | The first row, and the step from one row to the next. |
| `rankings.list.visibleitems` | | Players per page, 1 to 100 (default 10): each page asks the server for this many. |
| `rankings.list.next.key`, `rankings.list.previous.key` | | Keys that show the next and the previous page (default `D, R` and `U, L`; empty: lobby search's list keys). |
| `rankings.list.box` | box | Behind the whole list, relative to `rankings.list.pos`. |
| `rankings.list.header.rank`, `.name`, `.level`, `.wins`, `.title` | text | Column headings, relative to `rankings.list.pos`. `header.level` receives the server's name for the number (%s, such as `Power level`). |
| `rankings.list.row`, `rankings.list.self` | element | Behind each row, and behind the player's own row instead. |
| `rankings.list.rank` | text | Rank (%d), counting from 1. |
| `rankings.list.name` | text | Online name (%s). |
| `rankings.list.level` | text | Level (%s), as the server writes it (`1,000,000,000`). |
| `rankings.list.wins` | text | Ranked sets won (%d). |
| `rankings.list.title` | text | Title (%s); not drawn for a player who holds none. The default puts it under the name. |
| `rankings.list.empty` | text | Shown when no ranked set has settled, relative to `rankings.list.pos`. |
| `rankings.list.arrow.up`, `rankings.list.arrow.down` | sprite | Shown when there is a previous or a next page, in screen coordinates. |
| `rankings.mine.pos` | | The player's own row: the columns of `rankings.list` at this position, whichever page shows. |
| `rankings.mine.bg` | element | Behind the player's own row. |
| `rankings.mine.header` | text | A heading for the player's own row, relative to `rankings.mine.pos`. Not shown by default. |
| `rankings.mine.empty` | text | Shown in place of the row when the player has no ranked set, relative to `rankings.mine.pos`. |

In a game with tiers (the server's ranking settings, see [README.md, Tiers](README.md#tiers)) the screen also draws these. Nothing of them shows in a game without tiers, so a screenpack without them looks the same as before.

| Key | Type | Description |
|---|---|---|
| `rankings.list.tier` | text | The player's tier (%s: `Gold II`), or the placement text of a placing player (`Placement 1/3`). The default puts it under the level. |
| `rankings.list.tier.icon.<tier key>` | sprite | A sprite or animation per tier, by the tier's `key` (`rankings.list.tier.icon.gold.spr = 9000, 2`), relative to the row. No icons by default. |
| `rankings.list.header.tier` | text | Drawn in place of `header.level` in a game with tiers (%s: the server's name for the number). Default `%s / TIER`. |
| `rankings.mine.next` | text | The player's next tier (%s, %s: its name and the level it starts at), in screen coordinates. Default `NEXT: %s AT %s`, top right. |
| `rankings.mine.progress` | text | How far the player is from the next tier (%d: percent), in screen coordinates. |
| `rankings.mine.placement` | text | Shown in place of `rankings.mine.empty` while the player is placing (%s, %d, %d: the label, sets played, sets needed), relative to `rankings.mine.pos`. |

HOW RANKING WORKS is a panel over the list with the game's placement, tiers and titles, from the server's `ikemen_ranking_info` (see [README.md, How ranking works](README.md#how-ranking-works)). On a server without it, its hint does not show and its key does nothing. The key opens and closes it; while it is open, the list's page keys scroll it, and confirm and cancel close it.

| Key | Type | Description |
|---|---|---|
| `rankings.info.key` | | Keys that open and close the panel (default `s`, the start button). It is checked before the confirm keys, so a key in both opens the panel. |
| `rankings.info.hint` | text | A line about the key, in screen coordinates, once the server has answered. Default `START: HOW RANKING WORKS`. |
| `rankings.info.panel.<name>` | box | Boxes drawn behind the panel, in name order, in screen coordinates. |
| `rankings.info.title` | text | The panel's title, in screen coordinates. |
| `rankings.info.pos`, `rankings.info.spacing` | | The first line, and the step from one line to the next. |
| `rankings.info.visibleitems` | | Lines shown at a time (default 16). |
| `rankings.info.system` | text | The rating system (%s: its name, such as `Glicko-2`), shown for Glicko-2 or a game ranked by the conservative score. Default `RATING: %s`. |
| `rankings.info.conservative` | text | Shown under the system line when the game ranks by the conservative score. Default `RANKED BY RATING LESS ITS UNCERTAINTY`. |
| `rankings.info.repeat` | text | Shown when repeat sets against one opponent count less (%d, %s: the sets that count fully, the window in hours). Default `SAME OPPONENT: %d SETS IN %s HOURS COUNT FULLY`. |
| `rankings.info.points` | text | Shown in place of the system line in a game ranked by ladder points (%d, %d: the points of a win and of a loss). Default `LADDER POINTS: A WIN +%d, A LOSS -%d`. |
| `rankings.info.bonus` | text | Shown under the points line when beating a higher rating adds points (%d: the most it adds). Default `BEAT A HIGHER RATING: UP TO +%d MORE`. |
| `rankings.info.kept` | text | Shown after the tiers when a tier reached is kept (`tier_floor`). Default `A TIER REACHED IS KEPT`. |
| `rankings.info.placement` | text | The placement line (%s, %d: label, sets). |
| `rankings.info.tiers.header`, `rankings.info.titles.header` | text | Headings before the tiers and the titles. |
| `rankings.info.floor` | text | The lowest tier (%s: its name). |
| `rankings.info.tier` | text | A tier (%s, %s: its name, the level it starts at). |
| `rankings.info.apex` | text | A tier for the top players (%s, %s, %d: name, level, the rank needed). |
| `rankings.info.titleitem` | text | A title (%s, %s: its name, its conditions or description). Long lines are cut at the right edge. |
| `rankings.info.empty` | text | Shown when the game has no placement, tiers or titles (on a server the player added, with the unofficial line). |
| `rankings.info.unofficial` | text | On a server the player added, the panel's first line: `rankings.unofficial`'s text in this font (a text set here replaces it). |

The texts of the ranked search, found and result screens are `online.text` entries in `external/script/online.lua` (see [README.md, The screen after a ranked set](README.md#the-screen-after-a-ranked-set)), which a module can replace; those for tiers are `searching_tier`, `searching_placement`, `found_ranked`, `found_retry`, `ranked_placed`, `ranked_promoted`, `ranked_demoted`, `ranked_placement`, `ranked_title_earned`, `ranked_streak` and `ranked_damped`.

### Tournaments

The TOURNAMENTS screens (title menu item `onlinetournaments`, see [README.md, Tournaments (phase 2)](README.md#tournaments-phase-2-setups-calls-and-the-venue-board)) show the online server's tournaments and act on them through the server's `ikemen_tournament_*` RPCs: the list of tournaments, an event (sign-up, check-in, sets, standings and rules), **setup mode** (USE AS SETUP: this machine plays the sets the organiser calls to it, as local versus between its two controllers, and reports each result), the **venue board** and the organiser's **TO menu**. `external/script/tournament.lua` draws them from these `[Lobby Info]` keys, over `[LobbyBgDef]`, with the lobby's `localcoord`, fades, sounds, `status`, `textinput` and message boxes. On an engine without `nakama.rpc` the item does nothing.

Every tournament screen moves with up and down only (the bracket screen also takes left and right, `tournament.bracket.left.key` and `tournament.bracket.right.key`, which a screenpack can empty), and uses `tournament.menu`'s keys: `next` and `previous` move, `done` confirms, `cancel` (and Esc) goes back, and `extra` does each screen's one extra thing (it is checked before the confirm keys). On a setup, the call and result screens read each controller on its own: confirm on P1's controller is P1's, confirm on P2's is P2's, and cancel keys never confirm a result. The TO menu, the event settings and NEW TOURNAMENT are drawn in the style of lobby settings (`settings.panel`, `settings.title`, `settings.menu`, `settings.info`), without its add and subtract keys: confirm on a value cycles it, so a game with vertical menus only needs no left or right.

Player and setup names are online names or the organiser's entries, so the texts that show them need fonts with every character the lifebar's name fonts have (see [Fonts](#fonts)): `tournament.list.name`, `tournament.detail.name`, `tournament.event.name`, `tournament.event.next.opponent`, `tournament.event.status`, `tournament.sets.p1`, `tournament.sets.p2`, `tournament.standings.name`, `tournament.bracket.p1`, `tournament.bracket.p2`, `tournament.pools.name`, `tournament.call.setup`, `tournament.call.p1`, `tournament.call.p2`, `tournament.result.title`, `tournament.result.p1`, `tournament.result.p2`, `tournament.board.title`, `tournament.board.live.setup`, `tournament.board.live.p1`, `tournament.board.live.p2`, `tournament.board.next.pair`, `tournament.board.standings.name`, and `settings.menu` (the TO menu's rows).

Names shared by the screens:

| Key | Type | Meaning |
|---|---|---|
| `tournament.format.text.<format>` | text map | Format names: `single`, `double`, `pools`, `swiss`. |
| `tournament.phase.text.<phase>` | text map | `open` (sign-up), `pools`, `bracket`, `swiss`, `finished`. |
| `tournament.round.text.<key>` | text map | Round names, by the server's `round_info` key (%d: the round or pool number): `round`, `quarters`, `semis`, `final`, `winners`, `winners_quarters`, `winners_semis`, `winners_final`, the same with `losers`, `grand_final`, `grand_final_reset`, `pool`, `swiss`. A key the screenpack does not name shows as the key. |
| `tournament.bestof.text.<key>` | text map | Best-of per stage: `all` (%d), `pools` (%d), `top` (%d, %d: the cut and its best-of), `any` (no fixed score), `default` (%d: a setup's best-of when the event sets none). |
| `tournament.menu` | menu | The event menu, and the keys of every tournament screen: `tournament.menu.next.key` (`D`), `tournament.menu.previous.key` (`U`), `tournament.menu.done.key` (`a, b, c, x, y, z`), `tournament.menu.cancel.key` (`m`), `tournament.menu.extra.key` (`s`), with the usual menu keys (`tournament.menu.pos`, `tournament.menu.item.*`, `tournament.menu.arrow.*`, `tournament.menu.boxcursor.*`, `tournament.menu.boxbg.*`). |
| `tournament.ask` | text | Yes/no questions; `tournament.ask.text.<key>` holds the questions (`leave`, `setup`, `leavesetup`, `unregister`, `dispute`, `sendset`, `start`, `redraw`, `remove`, `dq`, `undo`; phase 4: `delete`, `deleteagain`, `unlink`, `deleteseries`) and the answers (`yes`, `no`). The cursor starts on the last answer (NO). |
| `tournament.ask.overlay` | box | Drawn under a question (`tournament.ask.overlay.col`, `.alpha`). |
| `tournament.ask.item` | text | The answers, at `tournament.ask.item.offset`, one `tournament.ask.item.spacing` apart; `tournament.ask.item.active` draws the highlighted one. |

**List.** Up and down move, confirm opens the highlighted event (or NEW TOURNAMENT, the top row), cancel goes back, the extra key shows all tournaments or the player's own. Running events come first, then open, then finished ones. The detail panel shows the highlighted event's rules and best-of once the server has sent them.

| Key | Type | Meaning |
|---|---|---|
| `tournament.title` | text | Screen title. |
| `tournament.count` | text | Number of tournaments listed (%d). |
| `tournament.filter` | text | `tournament.filter.text.all`, `tournament.filter.text.mine` (and `upcoming`, phase 4). |
| `tournament.list` | | `tournament.list.pos`, `tournament.list.spacing`, `tournament.list.visibleitems` (rows shown) and `tournament.list.box` (behind the list, relative to the first row). |
| `tournament.list.next`, `tournament.list.previous` | | Keys that move in the list (`.key`; empty: `tournament.menu`'s). |
| `tournament.list.row`, `tournament.list.active` | element | Behind each row, and behind the highlighted row instead; a visible box also clips the row's name and format. |
| `tournament.list.name` | text | Event name (%s). |
| `tournament.list.format` | text | Format (%s). |
| `tournament.list.entrants` | text | Entrant count (%d). |
| `tournament.list.state` | text map | `open`, `checkin`, `running`, `finished`, and `you` (the player is in it or organises it). |
| `tournament.list.new` | text | The NEW TOURNAMENT row. A server that does not let the player create one says so when it is confirmed. |
| `tournament.list.empty` | text | Shown when there is no tournament. |
| `tournament.list.arrow` | sprite | `tournament.list.arrow.up`, `tournament.list.arrow.down`: more rows above or below. |
| `tournament.detail` | | `tournament.detail.pos` and `tournament.detail.box` (behind the panel; a visible box clips its texts). |
| `tournament.detail.name`, `tournament.detail.format` | text | Name (%s); format and phase (%s). |
| `tournament.detail.you` | text map | `organiser`, `entrant`. |
| `tournament.detail.rules`, `tournament.detail.bestof` | text | The match rules, and the best-of per stage, one per line (%s), once the row has stayed highlighted `tournament.detailDelayFrames`. |

**Event.** A header, the event menu, the player's next set and a status line. The screen asks the server again every 10 seconds (every 3 while the player has an online call), and at once when a tournament notification arrives; when the player's set is called to a setup, a message says where (`tournament.event.status.text.called`). An online call shows in the next set's place: see [Online sets](#online-sets-phase-3) below.

| Key | Type | Meaning |
|---|---|---|
| `tournament.event.panel.<name>` | box | Boxes drawn behind the screen, in name order. |
| `tournament.event.name` | text | Event name (%s). |
| `tournament.event.phase` | text | Format and phase (%s, %s). |
| `tournament.event.entrants` | text | Players (%d). |
| `tournament.event.status` | text map | `notentered` (sign-up is open), `watching` (not entered, no sign-up), `requested`, `checkin`, `checkedin`, `waiting`, `called` (%s: the setup), `playing`, `eliminated`, `finished` (%s: the winner), and `scheduled` (phase 4, %s: the time left within a day of the start, the start time further ahead or once it is due). |
| `tournament.event.next` | | The next set panel at `tournament.event.next.pos`; `tournament.event.next.text.<key>`: `called` (%s: the setup), `ahead` (%d: sets ahead in the queue), `waiting` (%s: the set it waits for), `eliminated` (%d: the place), `champion`, `none`. |
| `tournament.event.next.bg` | element | Behind the panel. |
| `tournament.event.next.title` | text | Panel title. |
| `tournament.event.next.round` | text | Set and round (%s, %s). |
| `tournament.event.next.opponent` | text | Opponent (%s). |
| `tournament.event.next.setup` | text | Draws the `tournament.event.next.text` line. |
| `tournament.menu.itemname.<item>` | | `signup` (shown while sign-up is open to the player), `leave` (the player's own sign-up or request), `checkin` (while check-in is open), `sets`, `standings`, `bracket` (the charts below), `series` (an event in a series, phase 4), `rules`, `setup` (USE AS SETUP; not once finished), `board`, `organiser` (organisers only), `back`. An empty itemname hides an item. |
| `tournament.info` | text | The line at the bottom: `tournament.info.text.<item>`. |

**Sets, standings and rules.** One row per set or player. On the sets screen the extra key cycles the filter (all, ready, the player's own), and an organiser's confirm on a set offers REPORT (the winner, then a score the best-of allows, or no score), UNDO and OVERRIDE (done sets) and DQ. The rules screen shows a page at a time; up and down turn pages.

| Key | Type | Meaning |
|---|---|---|
| `tournament.sets.panel.<name>` | box | Boxes behind the sets screen (none by default), drawn in name order. |
| `tournament.sets.title` | text | Screen title. |
| `tournament.sets.filter` | text map | `all`, `ready`, `mine`. |
| `tournament.sets` | | `tournament.sets.pos`, `tournament.sets.spacing`, `tournament.sets.visibleitems` and `tournament.sets.box`; the standings screen uses them too. |
| `tournament.sets.row`, `tournament.sets.self`, `tournament.sets.active` | element | Behind each row, behind the player's own sets, and behind the highlighted row. |
| `tournament.sets.id`, `tournament.sets.round` | text | Set ID and round name (%s). |
| `tournament.sets.p1`, `tournament.sets.vs`, `tournament.sets.p2` | text | The players (%s). |
| `tournament.sets.state` | text map | `pending`, `ready`, `called` (%s: the setup), `playing` (followed by the live score, `tournament.board.games.text`, once a game has counted), `disputed`, `done` (%d, %d: the score), `won` (%s: the winner, without a score), `dead` (never played). |
| `tournament.sets.alert` | text | Optional font for a DISPUTED row's state (for example red), drawn at `tournament.sets.state`'s place; only its `font` matters. Unset: the state's own font. |
| `tournament.sets.empty` | text | Shown when there is no set. |
| `tournament.standings.panel.<name>` | box | Boxes behind the standings screen (none by default), drawn in name order. |
| `tournament.standings.title` | text | Screen title. |
| `tournament.standings.place`, `tournament.standings.name`, `tournament.standings.tag` | text | Place (%d), name and tag (%s). |
| `tournament.standings.record` | text | Wins and losses (%d, %d), when the standings have them. |
| `tournament.standings.empty` | text | Shown when there are no standings. |
| `tournament.rules.panel.<name>` | box | Boxes behind the rules screen (none by default), drawn in name order. |
| `tournament.rules.title` | text | Screen title. |
| `tournament.rules` | | `tournament.rules.pos`, `tournament.rules.spacing`, `tournament.rules.visibleitems`; `tournament.rules.text.<key>`: `bestof`, `match`, `notes` (headings) and `none` (no match rules: each setup's own options). |
| `tournament.rules.header`, `tournament.rules.line` | text | Headings, and the lines under them (the organiser's notes are wrapped to the screen). |

**Bracket.** BRACKET on the event menu shows the event as charts, a page at a time; the extra key turns the page (wrapping round), cancel goes back. Pages, in order: before the start, a DRAW PREVIEW of the first round (or the pools as drawn); a single elimination BRACKET; double elimination WINNERS, LOSERS and FINALS (the winners' and losers' finals, the grand final and its reset); a pools event's POOL 1, POOL 2... grids, then its bracket once the pools are over; a Swiss event's SWISS chart. It opens on the page that matters to the player: their pool, or the losers' bracket when their next set is there. Nothing to chart yet (an open Swiss event, no draw) shows `tournament.bracket.empty`.

A bracket is boxes joined by lines: each round a column, named over it (`tournament.round.text.<key>`, as the select screen's title), each set's box between the two it comes from. A box shows its players (a hidden opponent as `tournament.hidden.text`; a bye as BYE; a slot a loser drops into as LOSER W2-1) and their games; the winner and the loser have fonts of their own. The player's own sets, the sets on a setup, disputed sets and sets never played have their own box styles, and the lines of the player's winning path their own colour. The cursor starts on the player's next set. Up and down step through a column and go on to the next or previous column at its ends, so up and down alone reach every box; left and right follow the bracket (right to where the winner goes, left to where the top player came from). A held key repeats after 20 frames, every 4. A chart larger than the window scrolls with the cursor; the column names stay at the top. The line under the chart names the highlighted set, its round and its state (`tournament.sets.state.text`: on which setup, PLAYING with the live score, DISPUTED, the result). An organiser's confirm on a set opens the set's actions, as on the sets screen (a box of the draw preview, a bye or a grid's diagonal does nothing); for anyone else confirm goes back. When the player's set is called, the screen goes back to the event screen, which shows the call.

A pool's grid has a row a player, in the pool's order, and a column a player: the cell is the row player's result against the column's (their games first, or W or L without a score; - before it is played), then their wins and losses and their place in the pool. The Swiss chart has a row a player in standings order and a column a round: W or L with the opponent's row number, BYE, or - (not played yet), then the record and the Buchholz score. Up and down move between rows (and on to the next column at the end), left and right between columns; the cells scroll sideways while the names stay.

The window and the defaults fit 320x240: a single elimination bracket of up to 16 players fits without scrolling. `tournament.bracket.window` and `tournament.pools.window` are screen coordinates in `[Lobby Info]` `localcoord`; a screenpack with a wider `localcoord` sets them to its own width.

| Key | Type | Meaning |
|---|---|---|
| `tournament.bracket.panel.<name>` | box | Boxes behind the bracket screen (none by default), drawn in name order. |
| `tournament.bracket.title` | text | Screen title. |
| `tournament.bracket.page` | text map | The page's name: `bracket`, `winners`, `losers`, `finals`, `pool` (%d: the pool), `swiss`, `preview`. |
| `tournament.bracket.hint` | text | A line about the keys (empty by default). |
| `tournament.bracket` | | `tournament.bracket.window`: the chart's clipping window (x1, y1, x2, y2, screen coordinates; default 6, 26, 313, 214). |
| `tournament.bracket.margin` | | The chart's origin inside the window (default 4, 12); the column names use the top margin. |
| `tournament.bracket.size`, `tournament.bracket.spacing` | | A box's width and height (64, 15), and the gaps between columns and between boxes (12, 4). |
| `tournament.bracket.linewidth` | | Thickness of the lines (1). |
| `tournament.bracket.header` | text | The round names over the columns (%s), offset from the column's left and the chart's top. |
| `tournament.bracket.set`, `tournament.bracket.self`, `tournament.bracket.live`, `tournament.bracket.active`, `tournament.bracket.dead`, `tournament.bracket.disputed` | element | Box styles: every set; the player's own sets; sets on a setup (the text, empty by default, takes %s: the setup); the highlighted set; sets never played; disputed sets. The highlighted style wins, then disputed, live, self, dead. A style's box covers the whole `size`; its `box.coords` move the box's edges (x1, y1, x2, y2 added; default 0, 0, 0, 0). |
| `tournament.bracket.p1`, `tournament.bracket.p2` | text | The players, offset from the box's top left; cut at the box's edge, or at the score. |
| `tournament.bracket.score1`, `tournament.bracket.score2` | text | Their games (right-aligned by default), or DQ / NS for a set lost that way. |
| `tournament.bracket.winner`, `tournament.bracket.loser`, `tournament.bracket.alert` | text | Fonts of a set's winner and loser, and of a disputed set's players, drawn at `p1`'s or `p2`'s place; only their `font` matters. Unset: `p1`'s and `p2`'s own. |
| `tournament.bracket.line`, `tournament.bracket.line.self` | box | The lines between the boxes, and those of the player's winning path (`visible`, `col`, `alpha`). |
| `tournament.bracket.bye`, `tournament.bracket.tbd`, `tournament.bracket.from`, `tournament.bracket.dq`, `tournament.bracket.noshow` | | Their `.text`, drawn with `p1` or `p2` (`bye`: a slot nobody plays; `tbd`: a slot not decided yet, empty by default; `from`: %s, the set a loser drops from), or with the score (`dq`, `noshow`). |
| `tournament.bracket.detail` | text | The line naming the highlighted set (its ID, round and state). |
| `tournament.bracket.left`, `tournament.bracket.right` | | Keys that follow the bracket (`.key`; `L`, `R`); empty: up and down only. |
| `tournament.bracket.empty` | text | Shown when there is nothing to chart yet. |
| `tournament.pools` | | `tournament.pools.window` and `tournament.pools.margin`, as the bracket's (default 0, 12). |
| `tournament.pools.namewidth`, `tournament.pools.cell.size` | | The name column's width (70), and a cell's width and height (22, 12). |
| `tournament.pools.header` | text | Over each column: its number (%d), or `tournament.pools.round.text` on the Swiss chart; offset from the column's left and the grid's top. |
| `tournament.pools.num`, `tournament.pools.name` | text | A row's number (%d) and player (%s), offset from the row's top left. |
| `tournament.pools.row`, `tournament.pools.self`, `tournament.pools.active` | element | Behind each row, the player's own row, and the highlighted row; `box.coords` move the row's edges. |
| `tournament.pools.cursor`, `tournament.pools.diagonal` | box | The highlighted cell, and the cells of a player against themself. |
| `tournament.pools.win`, `tournament.pools.loss`, `tournament.pools.pending` | text | A cell won or lost (%d, %d: the row's games first), and one not played yet (also byes); offset from the cell's top left. |
| `tournament.pools.won`, `tournament.pools.lost`, `tournament.pools.bye`, `tournament.pools.swisswin`, `tournament.pools.swissloss`, `tournament.pools.round` | | Their `.text`: a win and a loss without a score; a Swiss bye; a Swiss win and loss (%d: the opponent's row); a Swiss column's name (%d: the round). |
| `tournament.pools.record`, `tournament.pools.rank`, `tournament.pools.buchholz` | text | The totals after the cells (offsets from the end of the cells): wins and losses (%d, %d), the place in the pool (%d; - until known), the Swiss Buchholz score (%d). |
| `tournament.pools.empty` | text | Shown when a pool has nobody. |

**Setup mode.** USE AS SETUP first asks for the setup's name (`textinput.text.setupjoin`, starting from the name this machine joined with last; empty leaves the account's name, cancel goes back), then joins the event as a setup and remembers it and the name in `T.prefsPath`. A machine that is a setup of the event already is not asked again, and a setup PC whose `-menu` path ends on `onlinetournaments` goes straight back into setup mode. While the organiser has not approved it, the screen shows the check code the organiser matches. Waiting for a call, it asks the server every 5 seconds (and at once when notified), and shows once why the last call ended. When a set is called, each player presses confirm on their own controller to say they are here (again to take it back); the extra key on either controller swaps sides until both are here. Then the set is played as versus between the two controllers, under the event's match rules (applied for the set only: the player's options and `config.ini` are never changed, and the character select screen's pop-up menu stays shut meanwhile), one game at a time: draws and quit games are played again, and both players pick again for each game. When the event switches sides (SWITCH SIDES), the players change sides after each game that counts, and their controllers follow them; when the winner keeps their pick (WINNER KEEPS), the winner of a game plays the next one with the same character and only the loser picks. The score, the paused set and the result screen stay by controller (P1 is the player at P1's controller), and the select title shows the games of the player on side 1 first. After each game that counts, the setup sends the live score to the server for the board and the TO menu. Leaving the character select screen pauses the set with its score: confirm goes on, the extra key asks whether to send it to the organiser as disputed with the leader as the winner (not with a level score), cancel leaves setup mode (the score is kept). After the deciding game, each player confirms the result on their own controller, or the extra key on either asks whether to dispute it; the report is sent, and kept in `T.pendingPath` until the server answers, across restarts. Cancel on the waiting screen asks whether to leave setup mode (YES keeps the registration; STOP BEING A SETUP removes it).

| Key | Type | Meaning |
|---|---|---|
| `tournament.call.panel.<name>` | box | Boxes behind the setup screens and the paused set. |
| `tournament.call.setup` | text | The setup's name (%s). |
| `tournament.call.stream` | text | Shown on the stream setup. |
| `tournament.call.wait`, `tournament.call.check` | text | While the setup waits for approval, and its check code (%s). |
| `tournament.call.idle` | text | Waiting for a call. |
| `tournament.call.title` | text | Above a call. |
| `tournament.call.set` | text | Set and round (%s, %s). |
| `tournament.call.p1`, `tournament.call.vs`, `tournament.call.p2` | text | The players on P1 and P2 (%s). |
| `tournament.call.p1state`, `tournament.call.p2state` | text map | `waiting`, `ready`. |
| `tournament.call.bestof` | text | Best-of (%d). |
| `tournament.call.rules` | text | The event's match rules (%s). |
| `tournament.call.timer` | text | Time since the call (%d minutes, %02d seconds). |
| `tournament.call.swap`, `tournament.call.hint` | text | Lines about the keys (the swap line until both players are here). |
| `tournament.call.paused` | text | The paused set's score (%d, %d). |
| `tournament.call.resume` | text map | `both` (the score has a leader), `level`. |
| `tournament.call.selecttitle` | | `tournament.call.selecttitle.text`: the character select title during a set (%s, %d, %d: the set's round name from `tournament.round.text.<key>`, such as WINNERS ROUND 1 or GRAND FINAL, and the score). |
| `tournament.call.selectset` | | `tournament.call.selectset.text`: the set's label in that title when the set has no round name (%s: the set, e.g. SET W1-1). |
| `tournament.call.ended` | text map | Why the last call ended (%s: the set): `recorded`, `organiser`, `disputed`, `uncalled`, `removed`, `changed`. |
| `tournament.result.panel.<name>` | box | Boxes behind the result screen. |
| `tournament.result.hold` | number | Frames a player must hold a done key to confirm (default 60, one second). A key already down when the screen opens counts only after it is let go, so a player mashing through the end of the fight never confirms by accident. 0 confirms on a press. |
| `tournament.result.title` | text | The winner and the score (%s, %d, %d). |
| `tournament.result.p1`, `tournament.result.p2` | text | The players (%s). |
| `tournament.result.p1state`, `tournament.result.p2state` | text | Each player's confirm, with `tournament.result.state.text.waiting`, `.holding` (while the key is held; empty keeps `.waiting`) and `.confirmed`. |
| `tournament.result.state` | text map | `waiting`, `holding`, `confirmed`. |
| `tournament.result.p1bar`, `tournament.result.p2bar` | box | Meters that fill while each player holds a done key, full once confirmed. `coords` is the full bar; it fills from x1 towards x2. Not drawn when `hold` is 0. |
| `tournament.result.hint` | text | A line about the keys; after both confirmed, it shows `tournament.result.sent.text`, then `tournament.result.recorded.text`, `tournament.result.disputed.text`, `tournament.result.saved.text` (no answer yet: it will be sent), or `tournament.result.refused.text` (the server refused it: it is not sent again, the organiser decides). |
| `tournament.result.sent`, `tournament.result.saved`, `tournament.result.refused`, `tournament.result.recorded`, `tournament.result.disputed` | | Their `.text`, drawn with `tournament.result.hint`. |
| `tournament.result.alert` | text | Optional font for the hint line when the set goes to the organiser (`disputed`) or the server refused the report (`refused`), drawn at `tournament.result.hint`'s place. Unset: the hint's own font. |

**Venue board.** Read only, for a screen at the venue: it asks the server every 5 seconds and turns its page every `tournament.board.pagetime` frames (the extra key turns it at once; cancel leaves): ON THE SETUPS with UP NEXT, RECENT RESULTS, bracket pages, and STANDINGS (pools, Swiss, or once finished). A page with nothing to show is left out. Bracket pages are drawn as the bracket screen's, without a cursor: window-sized parts of the bracket that still have sets to play, from the leftmost column with one (double elimination: winners, losers and, while the grand final is on, the finals, taken in turn), the pools that still have sets to play, or the top of the Swiss chart; at most `tournament.board.bracketpages` of them. For them the board also asks the server for the event (the `get` call, every 5 seconds; it counts against the server's read limit of 60 a minute per account, so a board and the player's own screens on one account stay well under it). A hidden opponent stays hidden on the board's brackets until the set is called, even when the board runs on the organiser's account. Online sets are rows of ON THE SETUPS, with ONLINE (`tournament.online.setup.text`) in the setup's place, and every set being played shows its live score once a game has counted. A hidden opponent (HIDE OPPONENTS) shows as `tournament.hidden.text` in UP NEXT.

| Key | Type | Meaning |
|---|---|---|
| `tournament.board.panel.<name>` | box | Boxes behind the venue board (none by default), drawn in name order. |
| `tournament.board.title`, `tournament.board.phase` | text | Event name (%s); phase (%s). |
| `tournament.board.pagetime` | | Frames a page shows (0: only the extra key turns pages). |
| `tournament.board.bracketpages` | | The most bracket pages (default 3; 0: none, and the board does not ask for the event). |
| `tournament.board.live.header` | text | ON THE SETUPS. |
| `tournament.board.live` | | `tournament.board.live.pos`, `tournament.board.live.spacing` (also the step of the recent results and the standings) and `tournament.board.live.visibleitems` (setups per page). |
| `tournament.board.live.row` | element | Behind each row (setups and recent results). |
| `tournament.board.live.setup` | text | The setup (%s); on the recent results page, the round. |
| `tournament.board.live.p1`, `tournament.board.live.vs`, `tournament.board.live.p2` | text | The players (%s). |
| `tournament.board.live.score` | text | A recent result's score (%d, %d); a set being played shows its live score here (`tournament.board.games.text`), and a called set that has not started shows `tournament.board.waiting.text` (%d: minutes). |
| `tournament.board.waiting` | | `tournament.board.waiting.text`. |
| `tournament.board.next.header`, `tournament.board.next` | | UP NEXT, at `tournament.board.next.pos`, `tournament.board.next.spacing`, `tournament.board.next.visibleitems`. |
| `tournament.board.next.round`, `tournament.board.next.pair` | text | Round (%s); the players (%s, %s). |
| `tournament.board.recent.header`, `tournament.board.recent` | | RECENT RESULTS, from `tournament.board.recent.pos`. |
| `tournament.board.standings.header`, `tournament.board.standings` | | STANDINGS, from `tournament.board.standings.pos`. |
| `tournament.board.standings.place`, `tournament.board.standings.name`, `tournament.board.standings.tag` | text | Place (%d), name and tag (%s). |
| `tournament.board.empty` | text | Shown when there is nothing yet. |

**TO menu and new tournaments.** The TO menu (ORGANISER on the event menu) asks the server every 3 seconds. ATTENTION lists disputes (REPORT, or confirm one player's claim), late players (NO-SHOW, RESTART TIMER, UNCALL), offline setups, sign-up requests (ADD, LINK TO, REFUSE) and new setups (APPROVE with a number, REMOVE); CALLS the queue (CALL TO a free setup, HOLD, STREAM MARK) and the sets on the setups (UNCALL, RESTART TIMER, NO-SHOW, REPORT); SETUPS approves, numbers, renames, pauses and removes setups; PLAYERS adds players (keyboard), answers requests, checks in, renames, seeds, disqualifies and removes them; EVENT SETTINGS changes the format, best-of, top cut and sign-up (while open), the match rules and the venue settings, and SAVE sends them. NEW TOURNAMENT (the list's top row) asks the name, format, best-of, sign-up and PLAY, creates the event and opens its TO menu.

For online events (phase 3) the TO menu adds:

- **EVENT SETTINGS:** PLAY (VENUE: setups only; ONLINE: every set between the players' own games; SETUPS FIRST: setups, then online), HOST (TOP or BOTTOM: which player hosts an online set), SWITCH SIDES and WINNER KEEPS (online sets and setups). While the event is open: AUTO CONFIRM (off, 1, 3 or 5 minutes before a single claim counts by itself, when a game was played), AUTO NO-SHOW, HIDE OPPONENTS, GF BEST OF (not for Swiss) and TEST AI (only when the server allows the organiser's account, or when it is on already).
- **ATTENTION:** `claimed` (one player claimed; CONFIRM CLAIM or REPORT), `noconnect` (the set could not connect 3 times; RESET SESSION, REPORT, NO-SHOW for either player), `noresult` (the session ended after a game with no claim; REPORT, RESET SESSION), `conflict` (a late claim differs from a result the server made by itself; UNDO, OVERRIDE, DISMISS) and `unlinked` (a ready set has a player without an account; LINK TO a sign-up request's account, REPORT).
- **CALLS:** an online set shows ONLINE in the setup's place; before it starts, each player's READY, ONLINE or OFFLINE (whether their game asked the server lately); while it plays, PLAYING and the live score.

| Key | Type | Meaning |
|---|---|---|
| `tournament.organiser.title` | | `tournament.organiser.title.text`: the TO menu's title. |
| `tournament.organiser.menu.itemname.<item>` | | `attention`, `calls`, `setups`, `players`, `event`, `schedule` and `series` (phase 4), `checkin`, `autocall`, `callnext`, `start`, `redraw`, `board`, `site`, `delete` (phase 4), `back`. Items show when they apply (CALLS and CALL THE NEXT SETS while running, CHECK-IN and START while open, REDRAW with the redraw option); an empty itemname hides one. |
| `tournament.organiser.info` | text map | `tournament.organiser.info.text.<item>`, drawn with `settings.info`. |
| `tournament.organiser.valuename` | | Values: `on`, `off`, `open`, `closed`, `online`, `offline`, `pending`, `any`, `bestof` (%d), `topcut` (%d), `minutes` (%d), `number` (%d: a setup without a name), `seed` (%d), and the maps `signup.<mode>` (`closed`, `request`, `open`), `setup_mode.<mode>` (`approve`, `open`), `stream_takes.<mode>` (`any`, `marked`). |
| `tournament.organiser.action` | | `tournament.organiser.action.text.<action>`: the action rows (`call` %s, `uncall`, `hold`, `unhold`, `mark`, `unmark`, `noshowp1` %s, `noshowp2` %s, `restart`, `report`, `confirm_a` %s, `confirm_b` %s, `approve`, `number`, `rename`, `stream`, `pause`, `remove`, `add`, `link` %s, `refuse`, `checkin`, `seed`, `dq`, `undo`, `override`, `winner` %s, `score` %d %d, `noscore`, `addplayer`, `requests` %d, `save`, `back`). |
| `tournament.organiser.setting` | | `tournament.organiser.setting.text.<setting>`: `format`, `bestof`, `poolsbestof`, `topcut`, `topbestof`, `gfbestof`, `signup`, `autoconfirm`, `autonoshow`, `testai`, `hideopponents`, `rounds`, `time`, `life`, `speed`, `guardbreak`, `dizzy`, `redlife`, `draws`, `switchsides`, `winnerkeeps`, `noshow`, `setupmode`, `streamtakes`, `play`, `host`. |
| `tournament.organiser.row` | | `tournament.organiser.row.text.<row>`: `upnext`, `onsetups`, `queue` (%s, %s, %s), `call` (%s, %s, %s, %s), `setup` (%s, %s), `player` (%s), `disputed` (%s, %s, %s), `claimed` (%s, %s, %s: a set one player claimed, waiting for the other), `late` (%s, %s), `offline` (%s, %s), `request` (%s), `setuprequest` (%s, %s), `none`, and the marks `held`, `marked`, `checkedin`, `linked`, `dropped`. |
| `tournament.create` | | `tournament.create.text.<key>`: `title`, `name`, `format`, `bestof`, `signup`, `play`, `create`, `back`, and `default` (the name it starts with); phase 4 adds the rows below. |

#### Online sets (phase 3)

An online event plays its sets between the two players' own games (see [README.md, Tournaments (phase 3): online sets](README.md#tournaments-phase-3-online-sets)). The online call panel and the claim panel take the place of the next set's box on the event screen: they use `tournament.event.next.pos` and `tournament.event.next.bg`, keep its round and opponent lines, and their offsets are from `tournament.event.next.pos`.

- **The online call panel.** YOUR SET IS CALLED, the set and round with its best-of, the opponent, and one state line: PRESS CONFIRM WHEN READY, READY, WAITING FOR the opponent, JOINING THE SET, or CANNOT CONNECT after a session that did not start. While a player is not ready, the no-show countdown shows under it (not after a failed attempt: the server's timer started again). Confirm (on any menu item) says READY, or takes it back; the extra key opens RULES. Once the server has made the set's session, the game joins it at once and the set starts; cancel while joining gives up the attempt (the call goes back to waiting for READY). A game started with `-netplay-ai`, in an event that allows test AI, says READY by itself.
- **The set.** Character select, versus and the rematch menu as in an online match, with the select title `tournament.call.selecttitle.text` (the games of a, then of b). The rematch menu offers REMATCH, SELECT and FORFEIT between games, and only EXIT after the deciding game. After each game that counts, the game sends the live score.
- **After the set.** Both games wait up to 10 seconds for the server's answer to their claims, then show it for 4 seconds: RECORDED, WAITING FOR YOUR OPPONENT, DISPUTED, THE SERVER HAS ANOTHER RESULT, or SAVED, WILL SEND (no answer yet: the game sends it again, across restarts, for 24 hours). When the opponent's game leaves the set after a game (it quit, crashed or lost its connection), the set ends at once: this game claims it by the opponent's forfeit and shows the same screen alone.
- **The claim panel.** When the opponent claimed and this player has not, the panel shows OPPONENT CLAIMED A WIN (or A LOSS) with the score, and how long until it counts by itself. The event menu gets CONFIRM (claims the same result) and REPORT A PROBLEM (asks first, then sends the set to the organiser); the cursor moves to CONFIRM when the claim arrives. The extra key is REPORT A PROBLEM on this panel. Neither the extra key nor a cancel key ever confirms a claim.
- **Hidden opponents.** With HIDE OPPONENTS, a redraw event's players see `tournament.hidden.text` in place of names until their set is called or done.

| Key | Type | Meaning |
|---|---|---|
| `tournament.online.title` | text | Above an online call (YOUR SET IS CALLED). |
| `tournament.online.ready`, `tournament.online.here`, `tournament.online.waiting`, `tournament.online.joining`, `tournament.online.failed` | text | The call's state line: not ready yet, ready, waiting for the other player (%s), joining the set, and the set could not connect. |
| `tournament.online.late` | text | The time left before a no-show (%d minutes, %02d seconds). |
| `tournament.online.setup` | | `tournament.online.setup.text`: the setup column of an online set (board, sets, the organiser's calls). |
| `tournament.claim.theirs`, `tournament.claim.theirslost` | text | The opponent claimed a win or a loss (%d, %d: the games). |
| `tournament.claim.counts` | text | Seconds until a single claim counts by itself (%d). |
| `tournament.claim.waiting`, `tournament.claim.recorded`, `tournament.claim.disputed`, `tournament.claim.saved`, `tournament.claim.conflict` | text | What became of this game's claim, on the claim panel and after an online set. |
| `tournament.menu.itemname.confirmclaim`, `tournament.menu.itemname.problem` | | CONFIRM and REPORT A PROBLEM: event menu items while the opponent's claim waits for this player. |
| `tournament.hidden` | | `tournament.hidden.text`: a hidden opponent (a redraw event's draw before the call). |
| `tournament.board.games` | | `tournament.board.games.text`: the live score of a set being played (%d, %d), in `tournament.board.live.score`'s place. |
| `tournament.organiser.valuename.play.<value>`, `tournament.organiser.valuename.host.<value>` | | PLAY (`off`, `all`, `overflow`) and HOST (`a`, `b`). |
| `tournament.organiser.attention` | text map | `tournament.organiser.attention.text.<kind>`: the online attention rows, `claimed` (%s, %s), `noconnect` (%s), `noresult` (%s), `conflict` (%s), `unlinked` (%s). The organiser actions `resetsession`, `confirmclaim` and `dismiss` are `tournament.organiser.action.text` keys. |
| `tournament.site.credit` | text | Bracket sites (phase 3b): the board's credit line (%s: the site's name). |
| `tournament.site.name.startgg`, `tournament.site.name.challonge` | | The sites' names. A site event's round names use `tournament.round.text.site` (%s); the organiser item is `tournament.organiser.menu.itemname.site`; the prompts are `textinput.text.sitetoken` and `textinput.text.siteref`. |

The `status` texts `status.text.tournaments` (loading the list), `status.text.tournament` (loading an event), `status.text.tournamentsend` (sending a change) and `status.text.tournamentsetup` (joining as a setup) show while the screens wait for the server; `textinput.text.entrant`, `textinput.text.setupname`, `textinput.text.setupjoin` and `textinput.text.tournamentname` are the keyboard prompts; `message.tournamentoff` (the server has tournaments off, or no tournament modules: Nakama answers code 5 or 12; the server's own code 5 refusals, such as `No such series` for a series deleted while it showed, keep the server's text), `message.tournamentjoined`, `message.tournamentrequested`, `message.tournamentclosed` and `message.tournamentfull` are sign-up messages. Other refusals show the server's own message.

#### Start times and series (phase 4)

A server with phase 4 (see [README.md, Tournaments (phase 4): schedules and series](README.md#tournaments-phase-4-schedules-and-series)) lets an event have a **start time**, with an optional **check-in window** that opens by itself before it, links events into a **series** with standings over its finished events, and lets the event's creator **delete** it. A host runs one tournament at a time (the server refuses a second START with `message.tournamentrunning`) and can have more scheduled. A start time never starts an event: the organiser presses START. The screens show these items only when the server's answers say it has them (`features`), so on an older server they look and send exactly as before.

Start times come from the server as Unix time; the screens show them in the player's own time zone with `nakama.localOffset(epoch)` (the engine's zone offset in seconds, from the device's zone also on Android) and count down from the server's own clock, so a wrong device clock or zone setting does not move them. `{wd}`, `{d}`, `{mon}`, `{hh}`, `{mi}` and `{yyyy}` in the `tournament.time.text` texts are the weekday and month names below, the day, the hour and minute (two digits, 24-hour clock) and the year.

- **List.** The extra key cycles all tournaments, the player's own and UPCOMING (open or running ones). Running events come first, then those with a start time (soonest first), then open ones without one, then finished ones. A row with a start time shows the time left (within a day) or its date in the state column; the detail panel adds the start time with the time left, and the series. Under NEW TOURNAMENT, SERIES opens the list of series.
- **Event.** While the event is open with a start time, the line under the phase shows it, and the status line says STARTS (`tournament.event.status.text.scheduled`) to a player who is in it or watches until check-in opens, and, once the start time has passed and the organiser has not pressed START, STARTING or LATE (`tournament.event.status.text.due`). SERIES (between BRACKET and RULES) opens the event's series.
- **NEW TOURNAMENT** adds START TIME (the time picker: DAY, HOUR, MINUTE, NO START TIME, SAVE, BACK; it starts on tomorrow at the next whole hour), CHECK-IN (the window before the start: off, 15, 30 or 60 minutes, `tournament.organiser.valuename.minutes`; shown once there is a start time) and SERIES (NONE, one of the player's series, or NEW SERIES). On a server whose tournaments default to its ranked rules (the list's `default_rules` and `default_best_of`), BEST OF starts on the ranked best-of (without ANY: the server would fill its own in), and ROUNDS and TIME (`tournament.organiser.setting.text.rounds` and `.time`) show the ranked rules; they are sent only when the organiser changes them.
- **TO menu.** SCHEDULE (the start time and check-in window, while the event is open), SERIES (link the event to one of the organiser's series, or leave its series) and DELETE (the creator only, asked twice: `tournament.ask.text.delete`, then `tournament.ask.text.deleteagain`). START shows the time left when the event has a start time.
- **Series.** The list of series (SERIES under NEW TOURNAMENT; the extra key shows all or the player's own, which use `tournament.series.self`; NEW SERIES first, in a game with NEW TOURNAMENT, names a series and opens it), and a series: its standings by default (rank, name, tag, events played and points; `tournament.series.info` shows the highlighted player's results event by event (the newest that fit 300 units, after `...` when older ones are left out), each as `tournament.series.text.result` with the place from `text.place`, and a result COUNT BEST leaves out in `text.dropped`), or its events (the extra key swaps them; an event row shows its start time or its winner, and confirm opens the event). The series is asked again every 10 seconds (`tournament.pollSeconds.series`); once it answers that the series is gone (another organiser deleted it), the server's text shows and the series screens close. The series' organisers get an ORGANISER row first, which opens their menu: RENAME, POINTS (STANDARD, FLAT, WINNER ONLY, or CUSTOM for a table a tool set), COUNT BEST (ALL, or the best 2 to 32 results), ADD EVENT (one of the tournaments the player organises in no series; the tournament's own update links it, so it takes organising both), REMOVE EVENT, DELETE SERIES (the series' creator only, asked twice: `tournament.ask.text.deleteseries`, then `tournament.ask.text.deleteagain`) and BACK (`tournament.organiser.action.text.back`).

| Key | Type | Meaning |
|---|---|---|
| `tournament.time.text.<key>` | text map | `date` (a start time in full), `short` (a date alone, on list rows more than a day away), `day` (the time picker's days), all with the `{...}` tokens; the time left: `days` (%d, %d: days, hours), `hours` (%d, %02d: hours, minutes), `minutes` (%d, rounded up); `due` (from the start time to an hour after it), `late` (after that); `wday1` to `wday7` (Sunday first) and `mon1` to `mon12`, the names `{wd}` and `{mon}` draw. |
| `tournament.filter.text.upcoming` | | The list's UPCOMING filter (with `all` and `mine`). |
| `tournament.list.series` | text | The SERIES row under NEW TOURNAMENT (drawn like `tournament.list.new`). |
| `tournament.detail.when`, `tournament.detail.series` | text | The detail panel's start time with the time left (%s), and the series' name (%s). The default `tournament.detail.rules.offset` is 0, 48, under them. |
| `tournament.event.when` | text | The start time with the time left (%s), under `tournament.event.phase`, while the event is open with a start time. |
| `tournament.event.status.text.scheduled` | | The status line before check-in opens (%s: the time left). |
| `tournament.event.status.text.due` | | The status line once the start time has passed, until START (%s: `tournament.time.text.due` or `late`). |
| `tournament.menu.itemname.series`, `tournament.info.text.series` | | The event menu's SERIES item (only for an event in a series) and its description. |
| `tournament.organiser.menu.itemname.schedule`, `.series`, `.delete` | | The TO menu's SCHEDULE (open events), SERIES and DELETE (the creator only) items, with `tournament.organiser.info.text.schedule`, `.series` and `.delete`. |
| `tournament.organiser.setting.text.starts`, `.checkin_minutes`, `.series` | | The rows START TIME, CHECK-IN WINDOW and SERIES. |
| `tournament.organiser.action.text.schedule`, `.linkseries`, `.leaveseries`, `.delete` | | Save the start time; link the event to a series, leave its series; delete the event. (`tournament.organiser.action.text.link` stays the sign-up request's LINK TO %s.) |
| `tournament.create.text.<key>` | | NEW TOURNAMENT's `starts`, `checkin`, `series`, `none`, `newseries`, and the time picker's `day`, `hour`, `minute`, `nostart`, `save`. |
| `tournament.ask.text.<key>` | | `delete`, `deleteagain` (asked after `delete`), `unlink` (leave the series), `deleteseries`. |
| `tournament.series.panel.<name>` | box | Boxes behind the series screens (none by default), drawn in name order. |
| `tournament.series.title`, `tournament.series.count` | text | The series' name (%s; the list of series shows `tournament.list.series.text` there) and its number of events (%d; not on the list of series). |
| `tournament.series.filter` | text map | `standings`, `events` (a series), `all`, `mine` (the list of series). |
| `tournament.series.info` | text | The highlighted standings row's results, event by event (%s; each place from `tournament.series.text.place`). |
| `tournament.series` | | `tournament.series.pos`, `tournament.series.spacing`, `tournament.series.visibleitems` (9) and `tournament.series.box`, as the sets screen's. |
| `tournament.series.row`, `tournament.series.self`, `tournament.series.active` | element | Behind each row, behind the player's own row, and behind the highlighted row. |
| `tournament.series.rank`, `tournament.series.name`, `tournament.series.tag` | text | A standings row's rank (%d; tied players share it), name and tag (%s). |
| `tournament.series.events`, `tournament.series.points` | text | Events played (%d) and points (%d). |
| `tournament.series.eventname`, `tournament.series.eventwhen`, `tournament.series.eventstate` | text | An event row's name (%s), start time or winner (%s), and state (text map: `open`, `running`, `finished`). The list of series draws a series' name with `eventname` and its number of events with `tournament.series.events`. |
| `tournament.series.empty` | text | Shown when there is nothing to list yet. |
| `tournament.series.text.<key>` | | `new` (the NEW SERIES row); the organiser's rows `organiser`, `rename`, `points`, `best`, `add`, `remove`, `delete`; the POINTS presets `points_standard`, `points_flat`, `points_winner`, `points_custom`; `best_all` (COUNT BEST: every event); `place` (%d: a result's place), `result` (%s, %d: that place and the result's points; default `%s/%d`) and `dropped` (%s: a result COUNT BEST leaves out; default `(%s)`), for `tournament.series.info`. |

`status.text.tournamentseries` shows while a series loads, `textinput.text.seriesname` names a new or renamed series, and `message.tournamentrunning` says why START was refused while the host's other tournament runs (the server's own text in other cases); an admin who is not the host sees `message.tournamenthostrunning` instead (%s: the host's running event).

## Background, music and related screens

- `[LobbyBgDef]` is the background of all lobby screens, of the RANKINGS screen and of the TOURNAMENTS screens. A screenpack without it gets its `[OptionBgDef]`, or its title background when that is missing too.
- Message boxes (a failed request, a room that closed) use `[Warning Info]`. Backing out of a connection uses the title menu's cancel key and `cancel.snd` (`[Title Info]`).
- `[Music]` `lobby.bgm` (with the usual `.loop`, `.volume` and other bgm keys) plays in the lobby screens and again after each match. Without it, the title music keeps playing, and starts again after each match.
- The character select title of a lobby match is `[Select Info]` `title.netplaylobby.text` (default `Online Lobby`).
- A setup's sets are versus matches: the versus and victory screens follow versus mode's settings, and the character select title is `tournament.call.selecttitle.text`.
- The versus and victory screens follow the screenpack's versus-mode settings; the victory screen appears when `[Victory Screen]` `enabled` and `vs.enabled` are 1.

## Example: a room with two columns of member cards

This `[Lobby Info]` excerpt turns the default room into two columns of four member cards, marks the host's card with a gold edge instead of a HOST text, and moves the room menu and the player menu into a bar under the cards. Every key not listed keeps its default. Elements placed for the default one-row slots (the connection type, the WATCHING badge, the P2P mark) are placed on the cards too, or hidden.

```ini
[Lobby Info]
; Member slots as two columns of four cards.
room.slot.pos = 16, 62
room.slot.spacing = 150, 29
room.slot.columns = 2
room.slot.bg.member.box.coords = -6, -11, 142, 15
room.slot.bg.self.box.coords = -6, -11, 142, 15
room.slot.bg.empty.box.coords = -6, -11, 142, 15
room.slot.bg.closed.box.coords = -6, -11, 142, 15
room.slot.cursor.box.coords = -7, -12, 143, 16
; First line: number and name, then the tag. Second line: region, bars,
; record, badge.
room.slot.name.offset = 8, 0
room.slot.tag.offset = 8, 5
room.slot.empty.offset = 8, -1
room.slot.closed.offset = 8, -1
room.slot.region.offset = 8, 10
room.slot.ping.offset = 30, 11
room.slot.ping.unknown.offset = 30, 10
room.slot.record.offset = 48, 10
room.slot.badge.standby.offset = 118, 10
room.slot.badge.ready.offset = 118, 10
room.slot.badge.next.offset = 118, 10
room.slot.badge.playing.offset = 118, 10
room.slot.badge.watching.offset = 118, 10
; Connection type at the right of the first line; no P2P mark next to
; bars measured over a direct connection (they keep their own colour).
room.slot.connection.wired.offset = 118, 0
room.slot.connection.wifi.offset = 118, 0
room.slot.connection.mobile.offset = 118, 0
room.slot.ping.direct.text =
; The host's card gets a gold edge instead of the HOST text.
room.slot.host.text =
room.slot.host.offset = 0, 0
room.slot.host.box.visible = 1
room.slot.host.box.coords = -6, -11, -5, 15
room.slot.host.box.col = 255, 214, 64

; Room menu and player menu as a bar under the cards.
room.panel.menubar.visible = 1
room.panel.menubar.coords = 4, 169, 316, 184
room.panel.menubar.col = 0, 0, 0
room.panel.menubar.alpha = 0, 112
room.menu.pos = 32, 180
room.menu.item.font = f-6x9.def, 0, 0, 160, 160, 176, 255, -1
room.menu.item.active.font = f-6x9.def, 0, 0, 255, 255, 255, 255, -1
room.menu.item.spacing = 51, 0
room.menu.boxcursor.coords = -27, -10, 26, 2
room.menu.boxbg.visible = 0
room.menu.next.key = R
room.menu.previous.key = L
room.playermenu.pos = 40, 180
room.playermenu.item.font = f-6x9.def, 0, 0, 160, 160, 176, 255, -1
room.playermenu.item.active.font = f-6x9.def, 0, 0, 255, 255, 255, 255, -1
room.playermenu.item.spacing = 60, 0
room.playermenu.boxcursor.coords = -30, -10, 29, 2
room.playermenu.boxbg.visible = 0
room.playermenu.next.key = R
room.playermenu.previous.key = L

; The results panel over the middle of the cards.
room.results.pos = 160, 112
```

The room menu's `next.key` and `previous.key` also move the PLAYERS cursor, so with this layout left and right step through the cards.

Sprites replace boxes and texts the same way. With the screenpack's own sprites (the numbers below are placeholders):

```ini
[Lobby Info]
; Badges as sprites: the box and text of each badge are turned off.
room.slot.badge.ready.spr = 700, 1
room.slot.badge.ready.text =
room.slot.badge.ready.box.visible = 0
; Flags instead of region codes; regions come from each player's server profile.
room.slot.flag.us.spr = 710, 0
room.slot.flag.jp.spr = 710, 1
; Signal-strength art instead of bars.
room.slot.ping.level.0.spr = 720, 0
room.slot.ping.level.1.spr = 720, 1
room.slot.ping.level.2.spr = 720, 2
room.slot.ping.level.3.spr = 720, 3
room.slot.ping.level.4.spr = 720, 4
```

## Script hooks and tunables

`lobby.lua` is loaded as the global `lobby` before the mods in `external/mods`, so a mod can change these fields when it loads:

| Field | Default | Meaning |
|---|---|---|
| `lobby.choices.<item>` | see [Lobby settings](#lobby-settings) | Values offered for each settings item. The server accepts size 2–8, max games 1–99, rounds 0–9, round time 10–999 seconds (0 default, -1 no limit), interval 3–30 seconds and spectators 0–10 seconds (0 off). |
| `lobby.matchChoices.<rule>` | see [Match settings](#match-settings) | Values offered for each match settings rule after not set (by rule key: `rounds`, `time`, `life`, `game_speed`, `max_draw_games`, `auto_guard`, `guard_break`, `dizzy`, `red_life`); `lobby.matchRuleItems` maps the items to the keys. The game clamps values as the ranked rules are (rounds 1–10, time 10–999 or -1, life 10–300, speed -9–9, draws -1–10). |
| `lobby.defaultSettings` | queue, 8 players, spectators 3 seconds | Settings a new lobby starts from. After the first lobby, lobby settings starts from the last settings used. |
| `lobby.requestFrames` | 720 | Frames to wait for the server before giving up. |
| `lobby.pingInterval` | 180 | Frames between round-trip measurements. |
| `lobby.reportInterval` | 900 | A new round trip is reported to the lobby when its bar count changes, or after this many frames when it moved by 20 ms or more. |
| `lobby.inputGuardFrames` | 12 | Frames of ignored input after a screen change. |
| `lobby.afterMatchGuardFrames` | 60 | Frames of ignored input after a match, so presses meant for the victory screen do not select READY. |
| `lobby.listDelayFrames` | 75 | Frames lobby search waits before refreshing after a room is left, so the list no longer shows the player in it (Nakama updates the listing about once a second). |
| `lobby.chatHistory` | 50 | Chat lines kept. |
| `lobby.chatLimit` | 80 | Longest chat message. |
| `lobby.nameLength` | `{2, 16}` | Shortest and longest online name, checked before the name is sent; the server checks the same. The lifebar's name fonts decide which characters a name can have. |
| `lobby.accountFrames` | 2100 | Frames to wait for the server to save a new online name. |
| `lobby.watchFrames` | 1800 | Frames full-screen watching waits for the match's stream to become playable. |
| `lobby.prefsPath` | `save/lobby.json` | Where this machine keeps WATCH AUTO / OFF and the match settings' last choices (rules, ranked matching, region). |
| `tournament.pollSeconds` | `{setup = 5, board = 5, organiser = 3, event = 10, online = 3, series = 10}` | Seconds between the tournament screens' polls of the server (which allows 90 a minute per account); a tournament notification polls at once. `online` is the event screen's poll while the player has an online call; `series` a series' screen's (phase 4). |
| `tournament.onlineWaitFrames`, `tournament.onlineWaitSeconds` | 600, 10 | How long the screen after an online set waits for the answer to the claim: in session frames while both games are in the session, in seconds when this game waits alone. |
| `tournament.onlineResultFrames` | 240 | Frames the screen after an online set shows the answer. |
| `tournament.prefsPath` | `save/tournament.json` | Where this machine keeps its tournament choices: the last event, the event it is a setup of (`setup = {server, id}`), which a `-menu` path ending on `onlinetournaments` opens straight away, and the name it last joined an event as a setup with (`setupname`). |
| `tournament.pendingPath` | `save/tournament_pending.json` | A setup's reports the server has not answered yet, per server: one at a time; sent again after 5 s, 15 s, then every 60 s (a report with no answer after `T.requestFrames` counts as a failure; after a reconnection it is sent again at once), dropped after 24 hours or when the server refuses them. |
| `tournament.detailDelayFrames` | 20 | Frames a row of the tournament list stays highlighted before the list asks the server for its rules and best-of (once per tournament each time the list loads), so that scrolling does not use up the server's read limit. |

The hook list `lobby.f_setupMatch` runs after the lobby has set up a match's rules, with the lobby's settings table as its argument:

```lua
hook.add('lobby.f_setupMatch', 'mymod', function(settings)
	-- settings.rounds, settings.time, settings.teams, settings.stage, ...
end)
```

Both players' games run it before the same match, and a netplay session only stays in sync if both make the same changes; a hook must therefore depend only on the settings table and on data that is the same on both machines.

`tournament.lua` is loaded as the global `tournament` (after `lobby`). The hook list `tournament.f_setupMatch` runs after a setup has set up a set's next game, with the call (`set`, `gen`, `a`, `b`, `best_of`, `rules`) as its argument; a set's games are local, so it needs no care for sync. The hook list `tournament.f_setupOnlineSet` runs after an online set's versus has been set up, with the online call (`set`, `gen`, `side`, `host`, `best_of`, `rules`, `sides`) as its argument; both games run it before the same set, so, as `lobby.f_setupMatch`, it must depend only on the call and on data that is the same on both machines.

The room is split into `lobby.newRoomState()` (its state from one frame to the next), `lobby.roomTick(rs, opts)` (one frame of input and lobby state; it never waits) and `lobby.roomDraw(rs, opts)` (draws the room without presenting the frame); `lobby.f_room()` loops over them. While a match plays in the window, the engine runs them from the hooks `game.watch_tick` (`roomTick` with `opts.watching`), `game.border_bg` and `game.border` (`roomDraw` with `opts.watching` and `opts.layer` `'bg'` or `'fg'`). A mod that draws over the room can add its own functions to those hooks while `watchWindowActive()` is true; it must not call `refresh()` from them. `lobby.f_autoWatch()` and `lobby.f_setAutoWatch(on)` read and set WATCH AUTO. The fight in the window loads through the engine (so the room keeps running around it): for that fight the lobby reads `Config.VsScreenLoading` as off through `gameOption`, without changing the option or config.ini.

`lobby.f_rules(settings, separator)` returns the rules summary described under [Value names](#value-names), for screenpacks that draw their own lobby elements.

## Limits

- For members who have not played each other, the connection bars show the round trip to the online server, which only approximates the connection between them.
- The connection type is reported by each member's game and is not verified; it describes only the link from the member's machine to the next device.
- A spectator sees the match at least one second after the players (the spectators setting), needs the players' game content, and does not see the victory and results screens.
- The match window has a fixed size in the screenpack; a widescreen stage is fitted inside it with bars. With a border it is the game rect, which a 4:3 fight fills. The watched match's music replaces the room's while it plays.
- The default fonts other than the chat's are small bitmap fonts that draw printable ASCII only, and `f-4x6` draws most lowercase letters as capitals. The chat's M PLUS 1 draws Latin and Japanese, not other scripts. [Fonts](#fonts) lists what the fonts that show names must cover.
- Text entry (lobby name, comment, room ID, chat) needs a keyboard.
- A tag is four digits taken from the account ID: two accounts share one about once in 10,000 pairs, and since new accounts are cheap, a tag identifies an account without proving who plays it.
