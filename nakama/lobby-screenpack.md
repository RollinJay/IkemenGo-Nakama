# Online lobby screens

An online lobby is a room on the online server where up to eight players gather to play one-on-one netplay matches in turn. Players find a lobby in a list of public lobbies, or join a private one with its room ID. In the lobby room, each member marks themselves ready; the lobby pairs ready members, the two paired players play their match over a direct connection between their machines, and the other members see who is playing, can watch the match a few seconds behind the players, and then see the result, before the next pairing starts. Players appear in lobbies under the online name they choose.

The lobby has three screens:

- **Lobby search**: the list of public lobbies, the details of the highlighted one, this player's online name, and actions to join, refresh, create a lobby, join by room ID, filter the list and change the name.
- **Lobby settings**: the lobby's name, size, format, match rules and spectators; used to create a lobby, and by the lobby's host to change it.
- **Lobby room**: the members with their state, connection type (wired, Wi-Fi or mobile), connection quality, region (set in each player's server profile) and record; the room menu; what the lobby is doing (waiting for players, a match being played, the last result); and the chat. Members who are not playing can watch the match being played from here.

`external/script/lobby.lua` draws these screens, and the online name entry, from the screenpack: texts, fonts, sprites, boxes, menus and positions from `[Lobby Info]`, the background from `[LobbyBgDef]`, the music from `[Music]`, and message boxes from `[Warning Info]` as on other screens. The engine's built-in defaults (`src/resources/defaultMotif.ini`) define a complete 320×240 `[Lobby Info]` layout, so the lobby works with a screenpack that sets none of these keys; a screenpack that restyles the lobby sets only the keys it changes. Two kinds of text are not screenpack keys and appear as they are, in English: messages from the server (a refused join such as "Lobby is full", or "Slow down" in chat) and the connection failure messages of the online scripts.

How the server runs a lobby (who plays whom, formats, tournaments, results without a winner, host actions, room IDs, watching) is described in [README.md, Lobbies](README.md#lobbies), and online names in [README.md, Online names](README.md#online-names). This document describes what the screens show and how a screenpack configures them.

## Adding the lobby to a screenpack

The lobby is opened from a title menu item named `onlinelobby`. The default title menu does not include it; a screenpack adds it where it wants it, for example in its network submenu:

```ini
[Title Info]
menu.itemname.menunetwork.onlinelobby = ONLINE LOBBIES
```

The game also needs a server profile (`data/online/servers.json`, see [README.md, Shipped client server profiles](README.md#shipped-client-server-profiles)), and fonts that can show every online name.

### Fonts

Online names are chosen from the characters the lifebar's name fonts can draw, because the fight screen shows each player's name in place of a character's name (see [README.md, Online names](README.md#online-names)). The lobby shows the same names, so the fonts of these texts need a glyph for each character the lifebar's name fonts have: `status` (the opponent while a match opens, the players while a watched match loads), `textinput` (the name entry), `browser.account`, `browser.detail.host`, `browser.detail.member`, `room.slot.name`, `room.status`, `room.match.p1`, `room.match.p2`, `room.results.winner`, `room.results.loser`, `room.results.reason`, `room.results.next`, `room.chat.name` and `room.chat.notice`. Several of them also show members' tags, and `room.slot.tag` shows only tags: a tag is four digits, which the default texts put in parentheses. In screenpack files, `;` and `#` start a comment even inside double quotes, so a text that needs either character is written between backquotes (`` `%s #%s` ``). A `\n` in a screenpack text starts a new line; one that a player types in a name, lobby name, comment or chat message does not.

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

The match settings screen comes before a quick match search (title menu item `onlinematch`, title `matchsettings.title.text.quickmatch`) and before hosting a host/join netplay game (`serverhost`, title `matchsettings.title.text.host`): the casual rules both players play by. Before a ranked search (`onlineranked`, title `matchsettings.title.text.ranked`) it shows only the `matching` item, `confirm` and `back`: whom the search may meet, as the server sets ranked rules. It is not a lobby screen, but it is drawn in the lobby settings' style, with `settings.panel`, the fonts and positions of `settings.title`, `settings.menu` and `settings.info`, and `settings.menu`'s cursor and keys; only its texts are its own (`matchsettings.*`). A screenpack that styles lobby settings styles this screen too.

| Item | Rule | Values offered |
|---|---|---|
| `rounds` | Rounds to win a match | Not set, 1 to 5 |
| `time` | Round time in seconds | Not set, 30, 45, 60, 90, 99, no limit |
| `life` | Life in percent | Not set, 50, 75, 100, 125, 150, 200 |
| `speed` | Game speed | Not set, slow 3 to fast 3 |
| `draws` | Draw games before a match ends in a draw | Not set, 0 to 3 |
| `autoguard`, `guardbreak`, `dizzy`, `redlife` | The game options of those names | Not set, off, on |
| `matching` | Ranked search only (always its first item): whom it may meet | Near my level (`valuename.matchnear`), open (`valuename.matchopen`) |
| `confirm` | Starts: hosts the game, or searches | |
| `back` | Back to the title menu | |

On the host's screen "not set" is **Default**, the host's own option, shown as `valuename.defaultvalue` (`DEFAULT (%s)`, with the option's value). On the quick match's it is **Any** (`valuename.any`): the player meets players whatever their value, and plays theirs (a rule both players leave at Any uses the host's option); players with different values never meet (see [README.md, Quick match rules](README.md#quick-match-rules)). The line at the bottom is `matchsettings.info.text.<item>`, with `matchsettings.info.text.default` (host) or `matchsettings.info.text.any` (quick match) under a rule's text. The screen remembers the last choices of each in `save/lobby.json`. Ranked searches show only `matching`, **Near my level** (players near the player's level, the default) or **Open** (any ranked player); the server decides how near is near and may turn open matching off (see [README.md, Ranked matching scope](README.md#ranked-matching-scope)); the choice is kept in `save/lobby.json` too. Joining a host/join game has no screen (the host decides), nor has the command line (`-ip`, `-nakama-match` and a `-menu` path that ends on one of these items start at once; a ranked search then searches near).

An empty name hides an item. An empty `matchsettings.menu.itemname.confirm` turns the screen off: the items then start at once, with the host's options, as before the screen, and ranked searches near the player's level; an empty `matchsettings.menu.itemname.matching` turns off the ranked search's screen alone. Do not put a `;` in these texts: it starts an INI comment. The value lists come from `lobby.matchChoices` (see [Script hooks and tunables](#script-hooks-and-tunables)).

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
| `autowatch` | Switches between WATCH AUTO (`room.menu.valuename.watchauto`) and WATCH OFF (`valuename.watchoff`); see [Watching a match](#watching-a-match). The choice is kept on this machine (`save/lobby.json`) and starts as AUTO. Offered when the screenpack has a match window. |
| `watch` | Watches the match being played (see [Watching a match](#watching-a-match)): in the room's window when the screenpack has one (also with WATCH OFF, or for a match this player stopped watching), full screen otherwise. Offered to members who are not playing, once the match's fight has started, when the lobby's spectators setting is not off and the window does not show or wait for the match already. |
| `players` | Moves a cursor over the member slots; confirm opens the player menu for that member. |
| `leave` | Leaves the lobby. Cancel first moves the cursor to this item, and leaves when pressed on it. |

The player menu (`room.playermenu`) has `mute` (hides that member's chat on this machine; shows `valuename.unmute` for a muted member), `kick` (host only: removes the member, who cannot rejoin this lobby), `host` (host only: hands the host role to the member) and `back`.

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
| `status.text.<key>` | text map | `connecting`, `searching`, `creating`, `finding` (looking up a room ID), `joining`, `pairing` (%s: the opponent), `session` (%s: the opponent), `account` (saving the online name), `watching` (%s, %s: the two players, while watching waits for the match), `rankings` (loading a page of the RANKINGS screen). |
| `status.overlay.col`, `status.overlay.alpha` | | Overlay drawn under the message. |
| `textinput` | text | Text entry for the lobby name, comment, room ID and online name. |
| `textinput.text.<key>` | text map | Prompts: `name`, `comment`, `code`, `account` (a new online name), `firstaccount` (the online name, on the first visit). |
| `textinput.overlay.col`, `textinput.overlay.alpha` | | Overlay drawn under the text entry. |
| `textinput.confirm.keycode`, `.trim.keycode`, `.truncate.keycode`, `.paste.keycode` | key | Confirm, clear, delete a character, paste. Also used by chat. |
| `valuename.<value>` | | Display names; see [Value names](#value-names). |
| `message.<key>` | | Texts shown in a message box: `nameinvalid`, `namefont` (%s: the characters the lifebar cannot draw), `namefailed` (see [Online name](#online-name)), `watchfailed`, `watchcontent` (see [Watching a match](#watching-a-match)). |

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

### Lobby room: header and menus

| Key | Type | Meaning |
|---|---|---|
| `room.panel.<name>` | box | Boxes drawn behind the room in name order, in screen coordinates. |
| `room.title` | text | Lobby name (%s). |
| `room.comment` | text | Comment (%s). |
| `room.code` | text | Room ID (%s). |
| `room.count` | text | Members and size (%d, %d). |
| `room.rules` | text | Rules summary (%s). |
| `room.menu` | menu | Items `ready`, `chat`, `settings`, `start`, `autowatch`, `watch`, `players`, `leave`; `valuename.unready`, `valuename.watchauto`, `valuename.watchoff` (what `autowatch` shows). |
| `room.playermenu` | menu | Items `mute`, `kick`, `host`, `back`; `valuename.unmute`. Drawn in place of the room menu. |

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
| `rankings.info.empty` | text | Shown when the game has no placement, tiers or titles. |

The texts of the ranked search, found and result screens are `online.text` entries in `external/script/online.lua` (see [README.md, The screen after a ranked set](README.md#the-screen-after-a-ranked-set)), which a module can replace; those for tiers are `searching_tier`, `searching_placement`, `found_ranked`, `found_retry`, `ranked_placed`, `ranked_promoted`, `ranked_demoted`, `ranked_placement`, `ranked_title_earned`, `ranked_streak` and `ranked_damped`.

## Background, music and related screens

- `[LobbyBgDef]` is the background of all lobby screens, and of the RANKINGS screen. A screenpack without it gets its `[OptionBgDef]`, or its title background when that is missing too.
- Message boxes (a failed request, a room that closed) use `[Warning Info]`. Backing out of a connection uses the title menu's cancel key and `cancel.snd` (`[Title Info]`).
- `[Music]` `lobby.bgm` (with the usual `.loop`, `.volume` and other bgm keys) plays in the lobby screens and again after each match. Without it, the title music keeps playing, and starts again after each match.
- The character select title of a lobby match is `[Select Info]` `title.netplaylobby.text` (default `Online Lobby`).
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
| `lobby.prefsPath` | `save/lobby.json` | Where this machine keeps WATCH AUTO / OFF. |

The hook list `lobby.f_setupMatch` runs after the lobby has set up a match's rules, with the lobby's settings table as its argument:

```lua
hook.add('lobby.f_setupMatch', 'mymod', function(settings)
	-- settings.rounds, settings.time, settings.teams, settings.stage, ...
end)
```

Both players' games run it before the same match, and a netplay session only stays in sync if both make the same changes; a hook must therefore depend only on the settings table and on data that is the same on both machines.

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
