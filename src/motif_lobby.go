package main

// Screenpack parameters for the online lobby screens ([Lobby Info] and
// [LobbyBgDef]). external/script/lobby.lua draws the screens; every element
// uses the engine's usual motif property types, so fonts, sprites,
// animations, localcoord and per-language sections work as elsewhere.
//
// Positions: all lobby coordinates use [Lobby Info] localcoord (320, 240 by
// default). An element's offset is relative to the position of the thing it
// belongs to (a list row, a slot, a panel's pos). Elements that belong to
// nothing (titles, the room ID) use screen coordinates, as in other screens.

// LobbyBoxProperties is a filled rectangle. coords are x1, y1, x2, y2
// relative to the position of the element that owns the box. Nothing is
// drawn unless visible = 1.
type LobbyBoxProperties struct {
	Visible    bool     `ini:"visible"`
	Coords     [4]int32 `ini:"coords"`
	Col        [3]int32 `ini:"col"`
	Alpha      [2]int32 `ini:"alpha" default:"255,0"`
	Layerno    int16    `ini:"layerno"`
	Localcoord [2]int32 `ini:"localcoord"`
	RectData   *Rect
}

// LobbyElementProperties is an animation or sprite and a text that share one
// offset, drawn over an optional box (its coords are relative to that
// offset). Any of the three can be left unset.
type LobbyElementProperties struct {
	AnimationTextProperties
	Box LobbyBoxProperties `ini:"box"`
}

type LobbyBrowserProperties struct {
	// panel.<name>: boxes drawn behind everything else on the screen, in
	// name order; coords are screen coordinates.
	Panel map[string]*LobbyBoxProperties `ini:"panel"`
	Title TextProperties                 `ini:"title"`
	// Menu items: join, search, create, code, filter, account, back.
	Menu    MenuProperties `ini:"menu"`
	Count   TextProperties `ini:"count"`   // %d: number of lobbies listed
	Account TextProperties `ini:"account"` // %s: this player's online name
	List    struct {
		Pos          [2]float32             `ini:"pos"`
		Spacing      [2]float32             `ini:"spacing"`
		VisibleItems int32                  `ini:"visibleitems" default:"5"`
		Box          LobbyBoxProperties     `ini:"box"` // panel behind the whole list
		Header       TextProperties         `ini:"header"`
		Row          LobbyElementProperties `ini:"row"`
		Active       LobbyElementProperties `ini:"active"`
		Name         TextProperties         `ini:"name"`    // %s
		Comment      TextProperties         `ini:"comment"` // %s
		Players      TextProperties         `ini:"players"` // %d, %d: members, size
		Format       TextProperties         `ini:"format"`  // %s: valuename of the format
		// text.<phase>: waiting, playing, results, finished; text.full
		// replaces it while the lobby is full.
		Phase TextMapProperties `ini:"phase"`
		Code  TextProperties    `ini:"code"` // %s: room ID
		Host  TextProperties    `ini:"host"` // %s: host name
		Empty TextProperties    `ini:"empty"`
		// Keys that move through the list; the menu keys move along the menu.
		Next struct {
			Key []string `ini:"key"`
		} `ini:"next"`
		Previous struct {
			Key []string `ini:"key"`
		} `ini:"previous"`
		Arrow struct {
			Up   AnimationProperties `ini:"up"`
			Down AnimationProperties `ini:"down"`
		} `ini:"arrow"`
	} `ini:"list"`
	Detail struct {
		Pos     [2]float32         `ini:"pos"`
		Box     LobbyBoxProperties `ini:"box"`
		Name    TextProperties     `ini:"name"`    // %s
		Comment TextProperties     `ini:"comment"` // %s
		Code    TextProperties     `ini:"code"`    // %s
		Host    TextProperties     `ini:"host"`    // %s
		Rules   TextProperties     `ini:"rules"`   // %s: rules summary
		Member  struct {
			TextProperties
			Spacing [2]float32 `ini:"spacing"`
		} `ini:"member"`
	} `ini:"detail"`
}

type LobbySettingsProperties struct {
	Panel map[string]*LobbyBoxProperties `ini:"panel"`
	Title TextMapProperties              `ini:"title"` // text.create, text.edit
	// Menu items: name, comment, size, format, maxgames, rounds, time,
	// teams, stage, start, interval, type, watch, confirm, back.
	Menu MenuProperties    `ini:"menu"`
	Info TextMapProperties `ini:"info"` // text.<item>: description of the highlighted item
}

// LobbyMatchSettingsProperties is the match settings screen shown before
// hosting a P2P game (serverhost), before a quick match search (onlinematch)
// and, with only its matching and region items, before a ranked search
// (onlineranked):
// external/script/lobby.lua, lobby.f_matchSettings. It is
// drawn in the lobby settings' style (settings.panel, settings.title's font,
// settings.menu's fonts, positions, cursor and keys, settings.info's font);
// only its texts are its own.
type LobbyMatchSettingsProperties struct {
	// text.host, text.quickmatch, text.ranked: the title of each screen.
	Title struct {
		Text map[string]string `ini:"text"`
	} `ini:"title"`
	// Menu items: matching (the ranked screen's only rule: valuename.matchnear
	// or valuename.matchopen), region (quick match and ranked searches:
	// valuename.regionpriority, MY REGION FIRST, or valuename.regionopen,
	// worldwide from the start; never on the host's screen), rounds, time,
	// life, speed, draws, autoguard, guardbreak, dizzy, redlife, confirm,
	// back. Order and hiding follow the INI; a hidden region item searches
	// MY REGION FIRST whatever was saved. An empty itemname.confirm turns
	// the screen off (hosting and searching start at once, with the host's
	// options and Any rules, as before; ranked searches near the player's
	// level, every search MY REGION FIRST), empty itemname.matching and
	// itemname.region the ranked screen alone.
	Menu struct {
		Itemname map[string]string `ini:"itemname"`
	} `ini:"menu"`
	// text.<item>: description of the highlighted item. Under a rule's text
	// comes what its first value means: text.default on the host's screen,
	// text.any on the quick match's.
	Info struct {
		Text map[string]string `ini:"text"`
	} `ini:"info"`
}

// LobbyServerPickerProperties is the server picker (external/script/
// servers.lua, servers.f_popup): with popup = 1, choosing onlinematch,
// onlineranked, onlinelobby or onlinerankings first opens it over the
// title menu, one row per server (its name; region and ping as the menu's
// item value; an OFFICIAL or UNOFFICIAL tag), then ADD SERVER and BACK.
// It is drawn in the lobby settings' style: a menu over panel boxes.
type LobbyServerPickerProperties struct {
	// 0 (the default): no popup, the items start as before.
	Popup bool `ini:"popup"`
	// Drawn over the title menu, under the panels.
	Overlay OverlayProperties              `ini:"overlay"`
	Panel   map[string]*LobbyBoxProperties `ini:"panel"`
	Title   TextProperties                 `ini:"title"`
	// One item per server, then itemname.add and itemname.back (an empty
	// name hides them). valuename.ping (%d: ms) and valuename.noping are
	// the ping after the region in the item value.
	Menu MenuProperties `ini:"menu"`
	// The tags of a row, relative to the row: official servers (shipped
	// or of the creator's signed list, whose ranking is the game's) and
	// unofficial ones (added by the player).
	Official   TextProperties `ini:"official"`
	Unofficial TextProperties `ini:"unofficial"`
	// text.official, text.unofficial, text.add, text.back: a line about
	// the highlighted row.
	Info TextMapProperties `ini:"info"`
	// Removes the highlighted server the player added (after a yes/no
	// question). A key that is also one of the screen's confirm keys
	// (menu.done.key here, browser.menu.done.key on the ONLINE SERVER
	// screen) confirms instead.
	Remove struct {
		Key []string `ini:"key"`
	} `ini:"remove"`
	Cursor struct {
		Move struct {
			Snd [2]int32 `ini:"snd" default:"-1,0"`
		} `ini:"move"`
		Done struct {
			Snd [2]int32 `ini:"snd" default:"-1,0"`
		} `ini:"done"`
	} `ini:"cursor"`
	Cancel struct {
		Snd [2]int32 `ini:"snd" default:"-1,0"`
	} `ini:"cancel"`
	// The yes/no notice before a ranked search on an unofficial server
	// (online.lua), once per server per run.
	Ranked struct {
		Unofficial struct {
			Text string `ini:"text"`
		} `ini:"unofficial"`
	} `ini:"ranked"`
}

type LobbyPingProperties struct {
	// thresholds: the highest round trip (ms) that still shows 4, 3, 2 and 1
	// bars; slower connections show 0 bars.
	Thresholds []int32                         `ini:"thresholds" default:"60,120,200,300"`
	Bars       int32                           `ini:"bars" default:"4"`
	Offset     [2]float32                      `ini:"offset"`
	Spacing    [2]float32                      `ini:"spacing"`
	Grow       [2]float32                      `ini:"grow"`
	On         LobbyBoxProperties              `ini:"on"`
	Off        LobbyBoxProperties              `ini:"off"`
	Level      map[string]*AnimationProperties `ini:"level"` // level.<0-4>: sprite instead of bars
	Text       TextProperties                  `ini:"text"`  // %d: round trip in ms
	Unknown    TextProperties                  `ini:"unknown"`
	// A round trip measured over two players' direct connection: directon
	// replaces on for the lit bars (when visible), and direct is drawn too
	// (its text receives the round trip, %d).
	DirectOn LobbyBoxProperties     `ini:"directon"`
	Direct   LobbyElementProperties `ini:"direct"`
}

type LobbySlotProperties struct {
	Pos     [2]float32 `ini:"pos"`
	Spacing [2]float32 `ini:"spacing"`
	Columns int32      `ini:"columns" default:"1"`
	// bg.<kind>: behind each slot; kinds: member, self (this player's slot),
	// empty, closed.
	Bg     map[string]*LobbyElementProperties `ini:"bg"`
	Cursor LobbyElementProperties             `ini:"cursor"`
	Number TextProperties                     `ini:"number"` // %d
	Name   TextProperties                     `ini:"name"`   // %s
	Tag    TextProperties                     `ini:"tag"`    // %s: the member's tag (account ID digits)
	Empty  TextProperties                     `ini:"empty"`
	Closed TextProperties                     `ini:"closed"`
	Host   LobbyElementProperties             `ini:"host"`
	Self   LobbyElementProperties             `ini:"self"`
	// badge.<state>: standby, ready, next, playing, watching.
	Badge  map[string]*LobbyElementProperties `ini:"badge"`
	Ping   LobbyPingProperties                `ini:"ping"`
	Region TextProperties                     `ini:"region"` // %s
	// connection.<type>: wired, wifi, mobile (nothing is drawn when the
	// member's connection type is unknown).
	Connection map[string]*LobbyElementProperties `ini:"connection"`
	// flag.<region>: sprite or animation per region code.
	Flag   map[string]*AnimationProperties `ini:"flag"`
	Record TextProperties                  `ini:"record"` // %d, %d: wins, losses
}

// LobbyMenuBarProperties is a menu drawn as one row: each item as wide as its
// text, spacing apart. The keys that confirm and cancel are those of the
// menu it shows.
type LobbyMenuBarProperties struct {
	Pos     [2]float32         `ini:"pos"`
	Spacing float32            `ini:"spacing" default:"8"`
	Box     LobbyBoxProperties `ini:"box"` // behind the bar; coords relative to pos
	Item    TextProperties     `ini:"item"`
	Active  TextProperties     `ini:"active"` // the highlighted item
	// Behind the highlighted item; coords relative to the item's position,
	// x2 widened by the item's width.
	Cursor LobbyBoxProperties `ini:"cursor"`
	Next   struct {
		Key []string `ini:"key"`
	} `ini:"next"`
	Previous struct {
		Key []string `ini:"key"`
	} `ini:"previous"`
}

// LobbyWatchProperties is the window in which a member who does not play
// watches the match while the room goes on around it.
type LobbyWatchProperties struct {
	// x, y, width, height in lobby coordinates. 0, 0, 0, 0: no window; the
	// room's WATCH item then watches full screen.
	// Named Rect, not Window: the boxes below look their parent's fields up
	// by name (getFieldFromHierarchy), and a Window there is the clipping
	// window SetRect reads.
	Rect [4]float32 `ini:"window"`
	// Drawn behind the window, frame first; coords relative to the window's
	// x, y.
	Frame LobbyBoxProperties `ini:"frame"`
	Bg    LobbyBoxProperties `ini:"bg"`
	// text.waiting until the match's stream can play, text.loading while
	// the match loads (%s, %s: the players); offset from the window's x, y.
	Text TextMapProperties `ini:"text"`
	// How the stream arrives while it plays: text.p2p (straight from the
	// host) or text.server (relayed by the lobby); offset from the window's
	// x, y.
	Transport TextMapProperties `ini:"transport"`
	// Volume of the watched match's music and sounds, percent.
	Volume int32 `ini:"volume" default:"50"`
	// Selecting the window while its match plays, for its rewind and
	// fast-forward controls (lobby.lua).
	Focus LobbyWatchFocusProperties `ini:"focus"`
}

// LobbyWatchFocusProperties: while the match plays in the window, the
// room's cursor moves from the menu bar onto the window (enter.key) and
// back (leave.key); confirming there (confirm.key, or the room menu's
// done.key less exit.key) selects the window. While it is selected,
// holding rewind.key goes back over what was watched, holding forward.key
// fast-forwards up to the stream's cushion, pressing live.key plays fast up
// to the cushion and pressing pause.key pauses and unpauses; exit.key, the
// room menu's cancel.key (less the controls' buttons) and Esc (Android's
// Back) give the cursor back to the menu bar. Box coords are relative to
// the window's x, y.
type LobbyWatchFocusProperties struct {
	// Drawn behind the window, in place of room.watch.frame, while the
	// cursor is on it (cursor) and while it is selected (frame).
	Cursor LobbyBoxProperties `ini:"cursor"`
	Frame  LobbyBoxProperties `ini:"frame"`
	// Drawn over the fight behind the hint.
	Bar LobbyBoxProperties `ini:"bar"`
	// Offset from the window's x, y. text.cursor while the cursor is on the
	// window; text.focused while it is selected, or text.rewind,
	// text.paused, text.live (going back to live), text.forward or
	// text.cushion (forward held at the stream's cushion: the window plays
	// as close to live as it can) while one applies.
	Hint TextMapProperties `ini:"hint"`
	// Offset from the window's x, y: shown while the window can be
	// selected and the cursor is on the menu bar.
	Tip   TextProperties `ini:"tip"`
	Enter struct {
		Key []string `ini:"key"`
	} `ini:"enter"`
	Leave struct {
		Key []string `ini:"key"`
	} `ini:"leave"`
	// Selects the window; empty: the room menu's done.key less exit.key.
	Confirm struct {
		Key []string `ini:"key"`
	} `ini:"confirm"`
	Rewind struct {
		Key []string `ini:"key"`
	} `ini:"rewind"`
	Forward struct {
		Key []string `ini:"key"`
	} `ini:"forward"`
	// Pressed: back to live (fast up to the cushion), and pause.
	Live struct {
		Key []string `ini:"key"`
	} `ini:"live"`
	Pause struct {
		Key []string `ini:"key"`
	} `ini:"pause"`
	// Back to the menu bar, from the window and from the selected window;
	// its buttons do not select the window (of the room menu's done.key,
	// the others do).
	Exit struct {
		Key []string `ini:"key"`
	} `ini:"exit"`
}

// LobbyMatchProperties is the room's in-game panel, shown while a match is
// played (room.match, room.bordered.match).
type LobbyMatchProperties struct {
	Pos    [2]float32             `ini:"pos"`
	Bg     LobbyElementProperties `ini:"bg"`
	Title  TextProperties         `ini:"title"`
	P1     TextProperties         `ini:"p1"` // %s
	P2     TextProperties         `ini:"p2"` // %s
	Vs     TextProperties         `ini:"vs"`
	Time   TextProperties         `ini:"time"`   // %d, %02d: minutes, seconds
	Streak TextProperties         `ini:"streak"` // %d, %s: straight wins, champion
	// The players' round trip over their direct connection, once measured.
	Link LobbyPingProperties `ini:"link"`
	// What that connection runs over, once reported: text.direct (a
	// direct path) or text.relay (through the server).
	Route TextMapProperties `ini:"route"`
}

// LobbyResultsProperties is the room's between-matches panel (room.results,
// room.bordered.results).
type LobbyResultsProperties struct {
	Pos    [2]float32             `ini:"pos"`
	Bg     LobbyElementProperties `ini:"bg"`
	Title  TextMapProperties      `ini:"title"`  // text.win, text.nocontest, text.finished
	Winner TextProperties         `ini:"winner"` // %s
	Loser  TextProperties         `ini:"loser"`  // %s
	Streak TextProperties         `ini:"streak"` // %d
	Reason TextMapProperties      `ini:"reason"` // text.<reason>, text.default: %s, %s: the players
	Next   TextProperties         `ini:"next"`   // %s, %s: the next pairing
	Timer  TextProperties         `ini:"timer"`  // %d
}

// LobbyChatProperties is the room's chat log and entry (room.chat,
// room.bordered.chat).
type LobbyChatProperties struct {
	Pos     [2]float32         `ini:"pos"`
	Spacing [2]float32         `ini:"spacing"`
	Lines   int32              `ini:"lines" default:"4"`
	Box     LobbyBoxProperties `ini:"box"`
	Name    TextProperties     `ini:"name"` // %s
	Text    TextProperties     `ini:"text"`
	Notice  TextMapProperties  `ini:"notice"` // text.<notice>: %s is the member
	Error   TextProperties     `ini:"error"`
	Input   struct {
		TextProperties                    // %s: the text typed so far
		Box            LobbyBoxProperties `ini:"box"`
	} `ini:"input"`
}

type LobbyRoomProperties struct {
	Panel   map[string]*LobbyBoxProperties `ini:"panel"`
	Title   TextProperties                 `ini:"title"`   // %s: lobby name
	Comment TextProperties                 `ini:"comment"` // %s
	Code    TextProperties                 `ini:"code"`    // %s: room ID
	Rules   TextProperties                 `ini:"rules"`   // %s: rules summary
	Count   TextProperties                 `ini:"count"`   // %d, %d: members, size
	// Menu items: ready, chat, settings, start, chart, autowatch, watch,
	// players, leave. autowatch shows valuename.watchauto or
	// valuename.watchoff; chart shows valuename.roundrobin in a round
	// robin lobby.
	Menu MenuProperties `ini:"menu"`
	// Actions on a chosen member: mute, kick, host, back.
	PlayerMenu MenuProperties      `ini:"playermenu"`
	Slot       LobbySlotProperties `ini:"slot"`
	// text.<status>: waiting, notready, waithost, waitall, waitentrant (%s),
	// results (%d), finished (%s), finishedtie (%s); kicked and closed are
	// shown in a message box when the room closes.
	Status  TextMapProperties      `ini:"status"`
	Match   LobbyMatchProperties   `ini:"match"`
	Results LobbyResultsProperties `ini:"results"`
	Chat    LobbyChatProperties    `ini:"chat"`
	Watch   LobbyWatchProperties   `ini:"watch"`
	// The room's layout while the window shows the match or waits for it:
	// the members (keys as slot) and the menu as a bar. The rest of the
	// room keeps its usual layout.
	Watching struct {
		Slots LobbySlotProperties    `ini:"slots"`
		Menu  LobbyMenuBarProperties `ini:"menu"`
	} `ini:"watching"`
	// The tournament chart (the menu's chart item, in a round robin or
	// bracket lobby once its tournament has started): the round-robin grid
	// or the bracket, drawn in tournament.pools' and tournament.bracket's
	// windows with their boxes, lines and texts. Its own: panel, title
	// (text.bracket, text.roundrobin), status (text.bracket: %s, the
	// current round; text.roundrobin: %d, %d, the match and the count;
	// text.finished) and hint.
	Chart struct {
		Panel  map[string]*LobbyBoxProperties `ini:"panel"`
		Title  TextMapProperties              `ini:"title"`
		Status TextMapProperties              `ini:"status"`
		Hint   TextProperties                 `ini:"hint"`
	} `ini:"chart"`
	// The select screen's title for a tournament lobby's match:
	// text.bracket (%s: the round, from tournament.round.text) and
	// text.roundrobin (%d, %d: the match and the count). Other lobbies
	// keep [Select Info]'s title.text.netplaylobby.
	SelectTitle LobbyTextMap `ini:"selecttitle"`
	// The room's layout with a configured border ([Video] Border): the
	// room in the strips beside the game rect, the watched match in the
	// game rect at full size.
	Bordered LobbyBorderedProperties `ini:"bordered"`
}

// LobbyBorderedProperties is the room's layout with a configured border
// ([Video] Border, room.bordered.*): the room's elements in the side strips
// left and right of the game rect, and the watched match in the game rect
// itself (setWatchWindowGame), at the size a fight has. lobby.lua uses it
// for the whole room, watching or not, when enabled, a border is configured
// and both strips are at least minstrip wide; otherwise the room keeps
// room.*.
//
// Its coordinates are in its own localcoord (1920, 1080 by default: one
// unit is one pixel of a 1920x1080 canvas, half a pixel at 960x540), and
// they are relative to an anchor rather than the screen, because the strips
// move with the border preset (borderStrips): each strip holds a column
// column.width units wide, centered in it, and an element anchored left or
// right (anchor.<element>) is placed from its column's top left; one
// anchored game from the game rect's centre. Keys it does not set are not
// taken from room.*.
type LobbyBorderedProperties struct {
	Enabled    bool     `ini:"enabled"`
	Localcoord [2]int32 `ini:"localcoord"`
	// The narrowest strip, in units, the layout is used with.
	MinStrip float32 `ini:"minstrip"`
	Column   struct {
		Width float32 `ini:"width"`
		// Drawn behind each strip's column, relative to its top left.
		Box LobbyBoxProperties `ini:"box"`
	} `ini:"column"`
	// anchor.<element> = left, right or game: title, comment, code, count,
	// rules, slot, status, menu, playermenu, match, results, chat,
	// transport (watch.transport), focus (watch.focus.bar, hint and tip).
	Anchor map[string]string `ini:"anchor"`
	// Drawn while the game rect shows no match, from its centre.
	Idle       LobbyElementProperties `ini:"idle"`
	Title      TextProperties         `ini:"title"`
	Comment    TextProperties         `ini:"comment"`
	Code       TextProperties         `ini:"code"`
	Rules      TextProperties         `ini:"rules"`
	Count      TextProperties         `ini:"count"`
	Menu       MenuProperties         `ini:"menu"`
	PlayerMenu MenuProperties         `ini:"playermenu"`
	Slot       LobbySlotProperties    `ini:"slot"`
	Status     TextMapProperties      `ini:"status"`
	Match      LobbyMatchProperties   `ini:"match"`
	Results    LobbyResultsProperties `ini:"results"`
	Chat       LobbyChatProperties    `ini:"chat"`
	// The watched match's frame, background, texts and selection, as
	// room.watch, in the game rect (window is not used): frame, bg,
	// focus.cursor and focus.frame coords are x1, y1 from the game rect's
	// top left and x2, y2 from its bottom right; text from its centre;
	// transport and focus.bar, hint and tip from their anchor's column.
	Watch LobbyWatchProperties `ini:"watch"`
}

// LobbyRankingsColumns are the texts of one leaderboard row: rank (%d),
// name (%s: the player's online name), level (%s: the level as the server
// writes it, 9,001), wins (%d: ranked sets won), title (%s: the title the
// player holds; not drawn when none) and tier (%s: the player's tier, Gold
// II, or the placement text; drawn only in a game with tiers, with
// tier.icon.<tier key>, a sprite or animation per tier, when the
// screenpack has one). Offsets are relative to the row.
type LobbyRankingsColumns struct {
	Rank  TextProperties `ini:"rank"`
	Name  TextProperties `ini:"name"`
	Level TextProperties `ini:"level"`
	Wins  TextProperties `ini:"wins"`
	Title TextProperties `ini:"title"`
	Tier  struct {
		TextProperties
		Icon map[string]*AnimationProperties `ini:"icon"`
	} `ini:"tier"`
}

// LobbyRankingsProperties is the RANKINGS screen (the title menu item
// onlinerankings, external/script/lobby.lua): a page of the game's ranked
// leaderboard, best first, and the player's own row under it. It shares
// [Lobby Info]'s localcoord, fonts lookup, fades, sounds, status texts and
// [LobbyBgDef] background.
type LobbyRankingsProperties struct {
	// panel.<name>: boxes drawn behind everything else, in name order;
	// coords are screen coordinates.
	Panel map[string]*LobbyBoxProperties `ini:"panel"`
	Title TextProperties                 `ini:"title"`
	Page  TextProperties                 `ini:"page"` // %d: the page number
	Hint  TextProperties                 `ini:"hint"`
	// On an unofficial server (one the player added): that its ranking is
	// the server's own, not the game's (%s: the server's name); in screen
	// coordinates. Not drawn on official servers.
	Unofficial TextProperties `ini:"unofficial"`
	List       struct {
		Pos          [2]float32         `ini:"pos"`
		Spacing      [2]float32         `ini:"spacing"`
		VisibleItems int32              `ini:"visibleitems" default:"10"` // rows per page (1 to 100)
		Box          LobbyBoxProperties `ini:"box"`                       // panel behind the whole list
		// Column headings, at list.pos; header.level receives the server's
		// name for the number (%s: "Power level").
		Header LobbyRankingsColumns   `ini:"header"`
		Row    LobbyElementProperties `ini:"row"`  // behind each row
		Self   LobbyElementProperties `ini:"self"` // behind the player's own row, in place of row
		LobbyRankingsColumns
		Empty TextProperties `ini:"empty"` // no player has a ranked set yet
		// Keys that show the next and the previous page.
		Next struct {
			Key []string `ini:"key"`
		} `ini:"next"`
		Previous struct {
			Key []string `ini:"key"`
		} `ini:"previous"`
		Arrow struct {
			Up   AnimationProperties `ini:"up"`
			Down AnimationProperties `ini:"down"`
		} `ini:"arrow"`
	} `ini:"list"`
	// The player's own row, whichever page shows: the list's columns at
	// mine.pos, over mine.bg; mine.empty when the player has no ranked set.
	Mine struct {
		Pos    [2]float32             `ini:"pos"`
		Bg     LobbyElementProperties `ini:"bg"`
		Header TextProperties         `ini:"header"`
		Empty  TextProperties         `ini:"empty"`
		// In a game with tiers: the next tier (%s, %s: its name and the
		// level it starts at) and the way there (%d: percent), in screen
		// coordinates (like title and page, not relative to mine.pos);
		// placement (%s, %d, %d: label, sets played, sets needed) in place
		// of empty while the player is placing.
		Next      TextProperties `ini:"next"`
		Progress  TextProperties `ini:"progress"`
		Placement TextProperties `ini:"placement"`
	} `ini:"mine"`
	// Info: how ranking works in the game (the server's
	// ikemen_ranking_info), a panel that info.key opens and closes over the
	// list: placement (%s, %d: label, sets), then the tiers under
	// tiers.header (floor: %s, the lowest tier's name; tier: %s, %s: name,
	// the level it starts at; apex: %s, %s, %d: name, level, top), then the
	// titles (titleitem: %s, %s: name, conditions) under titles.header,
	// info.visibleitems lines at a time from info.pos, info.spacing apart,
	// turned with the list's page keys; empty when the game has neither.
	// hint (drawn once the server has answered) tells which key opens it.
	// Nothing of it shows on a server without that RPC.
	Info struct {
		Key          []string                       `ini:"key"`
		Hint         TextProperties                 `ini:"hint"`
		Panel        map[string]*LobbyBoxProperties `ini:"panel"`
		Title        TextProperties                 `ini:"title"`
		Pos          [2]float32                     `ini:"pos"`
		Spacing      [2]float32                     `ini:"spacing"`
		VisibleItems int32                          `ini:"visibleitems" default:"16"`
		Tiers        struct {
			Header TextProperties `ini:"header"`
		} `ini:"tiers"`
		Titles struct {
			Header TextProperties `ini:"header"`
		} `ini:"titles"`
		// The rating system (%s: its name; Glicko-2, or a game not ranked
		// by its rating), the conservative score, and repeat opponents
		// (%d: free sets, %s: their window in hours): lines a classic
		// game does not show.
		System       TextProperties `ini:"system"`
		Conservative TextProperties `ini:"conservative"`
		Repeat       TextProperties `ini:"repeat"`
		// Ladder points (a game ranked by points, in place of the system
		// line): a win's and a loss's points (%d, %d), the most an upset
		// win adds (%d; left out when there is no bonus), and a tier
		// reached being kept (after the tiers; with tier_floor).
		Points    TextProperties `ini:"points"`
		Bonus     TextProperties `ini:"bonus"`
		Kept      TextProperties `ini:"kept"`
		Placement TextProperties `ini:"placement"`
		Floor     TextProperties `ini:"floor"`
		Tier      TextProperties `ini:"tier"`
		Apex      TextProperties `ini:"apex"`
		TitleItem TextProperties `ini:"titleitem"`
		Empty     TextProperties `ini:"empty"`

		// On an unofficial server the panel starts with the screen's
		// unofficial line (rankings.unofficial.text) in this font; its own
		// text, when set, replaces it.
		Unofficial TextProperties `ini:"unofficial"`
	} `ini:"info"`
}

// LobbyKeyProperties is a list of keys (a screen's next.key, extra.key).
type LobbyKeyProperties struct {
	Key []string `ini:"key"`
}

// LobbyTextOnly is a text a screen draws with another element's font
// (named where it is used).
type LobbyTextOnly struct {
	Text string `ini:"text"`
}

// LobbyTextMap is a map of texts (text.<key>) a screen draws with other
// elements' fonts.
type LobbyTextMap struct {
	Text map[string]string `ini:"text"`
}

// LobbyTournamentMenuProperties is the event screen's menu
// (tournament.menu): its done, cancel, next and previous keys, and
// extra.key, are the keys of every tournament screen. extra.key is read
// before done.key, so a button in both is the extra key.
type LobbyTournamentMenuProperties struct {
	MenuProperties
	Extra LobbyKeyProperties `ini:"extra"`
}

// LobbyTournamentProperties are the tournament screens (the title menu
// item onlinetournaments, external/script/tournament.lua): the list of
// tournaments, an event, its sets, standings and rules, a setup's call
// and result screens, the venue board and the organiser (TO) menu. They
// share [Lobby Info]'s localcoord, fonts lookup, fades, sounds, status,
// text entry and message texts and [LobbyBgDef]. Every screen moves with
// up and down only.
type LobbyTournamentProperties struct {
	// format.text.<format>: single, double, pools, swiss.
	Format TextMapProperties `ini:"format"`
	// phase.text.<phase>: pools, bracket, swiss; open before the start.
	Phase LobbyTextMap `ini:"phase"`
	// round.text.<key>: the round names of the server's round_info (%d:
	// the round or pool number).
	Round LobbyTextMap `ini:"round"`
	// bestof.text.<key>: all (%d), pools (%d), top (%d, %d: the cut and
	// its best-of), any (no fixed score), default (%d: a setup's best-of
	// when the event has none).
	Bestof LobbyTextMap `ini:"bestof"`
	// time.text.<key>: start times in the player's own zone (phase 4).
	// date, short and day take the tokens {wd} {d} {mon} {hh} {mi} {yyyy}
	// (a start time in full, a date alone, a day on the time picker);
	// days (%d, %d: days, hours), hours (%d, %02d: hours, minutes) and
	// minutes (%d) are the time left; due (from the start time to an hour
	// after it) and late (after that); wday1..wday7 (Sunday first) and
	// mon1..mon12 are the names {wd} and {mon} draw.
	Time LobbyTextMap `ini:"time"`

	// The list (the title menu item's first screen).
	Panel map[string]*LobbyBoxProperties `ini:"panel"`
	Title TextProperties                 `ini:"title"`
	Count TextProperties                 `ini:"count"` // %d: tournaments listed
	// text.all, text.mine: the extra key's filter.
	Filter TextMapProperties `ini:"filter"`
	List   struct {
		Pos          [2]float32             `ini:"pos"`
		Spacing      [2]float32             `ini:"spacing"`
		VisibleItems int32                  `ini:"visibleitems" default:"6"`
		Box          LobbyBoxProperties     `ini:"box"`
		Row          LobbyElementProperties `ini:"row"`
		Active       LobbyElementProperties `ini:"active"`
		Name         TextProperties         `ini:"name"`     // %s
		Format       TextProperties         `ini:"format"`   // %s: format.text.<format>
		Entrants     TextProperties         `ini:"entrants"` // %d
		// text.<state>: open, checkin, running, finished; text.you when the
		// player is in it or organises it.
		State TextMapProperties `ini:"state"`
		// The NEW TOURNAMENT row (when this account may create one).
		New TextProperties `ini:"new"`
		// The SERIES row under it (when the server has series, phase 4).
		Series TextProperties `ini:"series"`
		Empty  TextProperties `ini:"empty"`
		// Keys that move through the list (tournament.menu's when empty).
		Next     LobbyKeyProperties `ini:"next"`
		Previous LobbyKeyProperties `ini:"previous"`
		Arrow    struct {
			Up   AnimationProperties `ini:"up"`
			Down AnimationProperties `ini:"down"`
		} `ini:"arrow"`
	} `ini:"list"`
	Detail struct {
		Pos    [2]float32         `ini:"pos"`
		Box    LobbyBoxProperties `ini:"box"`
		Name   TextProperties     `ini:"name"`   // %s
		Format TextProperties     `ini:"format"` // %s
		// text.<state>: organiser, entrant, requested.
		You TextMapProperties `ini:"you"`
		// The start time and the time left (%s), and the series (%s).
		When   TextProperties `ini:"when"`
		Series TextProperties `ini:"series"`
		Rules  TextProperties `ini:"rules"`  // %s: the match rules
		Bestof TextProperties `ini:"bestof"` // %s: best-of per stage
	} `ini:"detail"`

	// The event screen.
	Event struct {
		Panel    map[string]*LobbyBoxProperties `ini:"panel"`
		Name     TextProperties                 `ini:"name"`     // %s
		Phase    TextProperties                 `ini:"phase"`    // %s, %s: format, phase
		Entrants TextProperties                 `ini:"entrants"` // %d
		// The start time and the time left (%s), under the phase while the
		// event is open with a start time.
		When TextProperties `ini:"when"`
		// text.<key>: notentered, watching, requested, checkin, checkedin, waiting,
		// called (%s: the setup), playing, eliminated, finished (%s: the
		// winner), scheduled (%s: the start time).
		Status TextMapProperties `ini:"status"`
		// The player's next set.
		Next struct {
			Pos      [2]float32             `ini:"pos"`
			Bg       LobbyElementProperties `ini:"bg"`
			Title    TextProperties         `ini:"title"`
			Round    TextProperties         `ini:"round"`    // %s, %s: set, round
			Opponent TextProperties         `ini:"opponent"` // %s
			Setup    TextProperties         `ini:"setup"`    // a line of text.<key>
			// text.<key>: called (%s: the setup), ahead (%d), waiting (%s:
			// the set), eliminated (%d: place), champion, none.
			Text map[string]string `ini:"text"`
		} `ini:"next"`
	} `ini:"event"`
	// Menu items: confirmclaim, problem (an online set's claim waiting for
	// this player), signup, leave, checkin, sets, standings, bracket,
	// series, rules, setup, board, organiser, back. Its keys are every tournament screen's.
	Menu LobbyTournamentMenuProperties `ini:"menu"`
	// text.<item>: the highlighted event menu item's description.
	Info TextMapProperties `ini:"info"`

	// Sets: one row a set (rankings.list's geometry).
	Sets struct {
		Panel        map[string]*LobbyBoxProperties `ini:"panel"`
		Title        TextProperties                 `ini:"title"`
		Filter       TextMapProperties              `ini:"filter"` // text.all, text.ready, text.mine
		Pos          [2]float32                     `ini:"pos"`
		Spacing      [2]float32                     `ini:"spacing"`
		VisibleItems int32                          `ini:"visibleitems" default:"9"`
		Box          LobbyBoxProperties             `ini:"box"`
		Row          LobbyElementProperties         `ini:"row"`
		Self         LobbyElementProperties         `ini:"self"`   // the player's own sets
		Active       LobbyElementProperties         `ini:"active"` // the highlighted row
		ID           TextProperties                 `ini:"id"`     // %s
		Round        TextProperties                 `ini:"round"`  // %s
		P1           TextProperties                 `ini:"p1"`     // %s
		Vs           TextProperties                 `ini:"vs"`
		P2           TextProperties                 `ini:"p2"` // %s
		// text.<state>: pending, ready, called (%s: the setup), playing,
		// disputed, done (%d, %d), won (%s: a result without a score),
		// dead.
		State TextMapProperties `ini:"state"`
		// The font of a DISPUTED row's state, drawn at state's place (unset:
		// state's own font).
		Alert TextProperties `ini:"alert"`
		Empty TextProperties `ini:"empty"`
	} `ini:"sets"`
	Standings struct {
		Panel  map[string]*LobbyBoxProperties `ini:"panel"`
		Title  TextProperties                 `ini:"title"`
		Place  TextProperties                 `ini:"place"`  // %d
		Name   TextProperties                 `ini:"name"`   // %s
		Tag    TextProperties                 `ini:"tag"`    // %s
		Record TextProperties                 `ini:"record"` // %d, %d: wins, losses
		Empty  TextProperties                 `ini:"empty"`
	} `ini:"standings"`
	// A series (phase 4): its standings (placement points summed over its
	// finished events) or its events, one row each in the geometry of
	// sets and standings; the extra key swaps the two, and on the series
	// list it shows all series or the player's own.
	Series struct {
		Panel map[string]*LobbyBoxProperties `ini:"panel"`
		Title TextProperties                 `ini:"title"` // %s: the series' name
		Count TextProperties                 `ini:"count"` // %d: its events
		// The highlighted standings row's results, event by event (%s).
		Info TextProperties `ini:"info"`
		// text.standings, text.events (a series); text.all, text.mine (the
		// series list).
		Filter       TextMapProperties      `ini:"filter"`
		Pos          [2]float32             `ini:"pos"`
		Spacing      [2]float32             `ini:"spacing"`
		VisibleItems int32                  `ini:"visibleitems" default:"9"`
		Box          LobbyBoxProperties     `ini:"box"`
		Row          LobbyElementProperties `ini:"row"`
		Self         LobbyElementProperties `ini:"self"`   // the player's own row
		Active       LobbyElementProperties `ini:"active"` // the highlighted row
		// Standings rows.
		Rank   TextProperties `ini:"rank"`   // %d
		Name   TextProperties `ini:"name"`   // %s
		Tag    TextProperties `ini:"tag"`    // %s
		Points TextProperties `ini:"points"` // %d
		Events TextProperties `ini:"events"` // %d: events played
		// Event rows; the list of series draws a series' name with
		// eventname and its number of events with events.
		EventName TextProperties `ini:"eventname"` // %s
		EventWhen TextProperties `ini:"eventwhen"` // %s: the start time, or the winner
		// text.<state>: open, running, finished.
		EventState TextMapProperties `ini:"eventstate"`
		Empty      TextProperties    `ini:"empty"`
		// text.<key>: new (the NEW SERIES row); the series organiser's
		// rows organiser, rename, points, best, add, remove, delete; the
		// POINTS presets points_standard, points_flat, points_winner and
		// points_custom (a table set by a tool); best_all (COUNT BEST:
		// every event); place (%d: a result's place in info), result (%s,
		// %d: that place and the result's points) and dropped (%s: a
		// result COUNT BEST leaves out). Flat keys: a text map's key
		// cannot also be a group.
		Text map[string]string `ini:"text"`
	} `ini:"series"`
	// The bracket screen (BRACKET on the event menu) and the venue
	// board's bracket pages: brackets as boxes joined by lines. Positions
	// inside the chart window are chart pixels; boxes are size apart by
	// spacing, and a box's elements (set, self, live, active, dead,
	// disputed) draw their box over the whole size, coords moving its edges
	// (x1, y1, x2, y2 added to the box's own; 0, 0, 0, 0 fills it).
	Bracket struct {
		Panel map[string]*LobbyBoxProperties `ini:"panel"`
		Title TextProperties                 `ini:"title"`
		// text.<page>: bracket, winners, losers, finals, pool (%d), swiss,
		// preview.
		Page TextMapProperties `ini:"page"`
		Hint TextProperties    `ini:"hint"`
		// The chart's clipping window, x1, y1, x2, y2 in screen
		// coordinates. Named Area: the boxes below look their parent's
		// fields up by name, and a Window there would clip them.
		Area [4]float32 `ini:"window"`
		// The chart's origin inside the window; the column headers use the
		// top margin.
		Margin    [2]float32 `ini:"margin"`
		Size      [2]float32 `ini:"size"`    // a box's width, height
		Spacing   [2]float32 `ini:"spacing"` // gaps between columns, between boxes
		Linewidth int32      `ini:"linewidth" default:"1"`
		// The round names over the columns, pinned to the window's top
		// (offset from the column's x and the chart's top).
		Header TextProperties `ini:"header"`
		// Box styles, by priority: active (the cursor) > disputed > live
		// (on a setup; text: %s, the setup) > self (the player's sets) >
		// dead > set.
		Set      LobbyElementProperties `ini:"set"`
		Self     LobbyElementProperties `ini:"self"`
		Live     LobbyElementProperties `ini:"live"`
		Active   LobbyElementProperties `ini:"active"`
		Dead     LobbyElementProperties `ini:"dead"`
		Disputed LobbyElementProperties `ini:"disputed"`
		// The players (offsets from the box's top left) and their scores.
		P1     TextProperties `ini:"p1"`
		P2     TextProperties `ini:"p2"`
		Score1 TextProperties `ini:"score1"`
		Score2 TextProperties `ini:"score2"`
		// Fonts of a set's winner and loser, and of a disputed set's
		// players, drawn at p1's or p2's place (unset: p1's and p2's own).
		Winner TextProperties `ini:"winner"`
		Loser  TextProperties `ini:"loser"`
		Alert  TextProperties `ini:"alert"`
		// The connecting lines; line.self draws the player's winning path.
		Line struct {
			LobbyBoxProperties
			Self LobbyBoxProperties `ini:"self"`
		} `ini:"line"`
		Bye    LobbyTextOnly `ini:"bye"`
		Tbd    LobbyTextOnly `ini:"tbd"`
		From   LobbyTextOnly `ini:"from"` // %s: the set a loser drops from
		Dq     LobbyTextOnly `ini:"dq"`
		Noshow LobbyTextOnly `ini:"noshow"`
		// The highlighted set: its ID, round and state (sets.state.text).
		Detail TextProperties     `ini:"detail"`
		Left   LobbyKeyProperties `ini:"left"`
		Right  LobbyKeyProperties `ini:"right"`
		Empty  TextProperties     `ini:"empty"`
	} `ini:"bracket"`
	// Round-robin pool grids and the Swiss chart, on the bracket screen
	// and the board. A row: its number and name in the name column (which
	// does not scroll), then one cell a column, then the totals.
	Pools struct {
		Area      [4]float32 `ini:"window"`
		Margin    [2]float32 `ini:"margin"`
		Namewidth float32    `ini:"namewidth" default:"70"`
		Cell      struct {
			Size [2]float32 `ini:"size"`
		} `ini:"cell"`
		Header TextProperties `ini:"header"` // column numbers (%d) and rounds
		Num    TextProperties `ini:"num"`    // %d
		Name   TextProperties `ini:"name"`   // %s
		// Row styles (box coords move the row's edges, as bracket's).
		Row    LobbyElementProperties `ini:"row"`
		Self   LobbyElementProperties `ini:"self"`
		Active LobbyElementProperties `ini:"active"`
		// The highlighted cell, and the grid's diagonal (coords as above).
		Cursor    LobbyBoxProperties `ini:"cursor"`
		Diagonal  LobbyBoxProperties `ini:"diagonal"`
		Win       TextProperties     `ini:"win"`     // %d, %d: the row's games first
		Loss      TextProperties     `ini:"loss"`    // %d, %d
		Pending   TextProperties     `ini:"pending"` // also byes and sets never played
		Won       LobbyTextOnly      `ini:"won"`     // a win without a score
		Lost      LobbyTextOnly      `ini:"lost"`
		Bye       LobbyTextOnly      `ini:"bye"`
		Swisswin  LobbyTextOnly      `ini:"swisswin"`  // %d: the opponent's row
		Swissloss LobbyTextOnly      `ini:"swissloss"` // %d
		Round     LobbyTextOnly      `ini:"round"`     // a Swiss column (%d)
		// Totals, offsets from the end of the cells: wins-losses (%d, %d),
		// the pool place (%d), the Swiss Buchholz score (%d).
		Record   TextProperties `ini:"record"`
		Rank     TextProperties `ini:"rank"`
		Buchholz TextProperties `ini:"buchholz"`
		Empty    TextProperties `ini:"empty"`
	} `ini:"pools"`
	// Rules: best-of per stage, match rules, the organiser's notes.
	Rules struct {
		Panel        map[string]*LobbyBoxProperties `ini:"panel"`
		Title        TextProperties                 `ini:"title"`
		Pos          [2]float32                     `ini:"pos"`
		Spacing      [2]float32                     `ini:"spacing"`
		VisibleItems int32                          `ini:"visibleitems" default:"16"`
		Header       TextProperties                 `ini:"header"`
		Line         TextProperties                 `ini:"line"`
		// text.<key>: bestof, match, notes (headers), none (no rules).
		Text map[string]string `ini:"text"`
	} `ini:"rules"`

	// A setup's screens (USE AS SETUP).
	Call struct {
		Panel   map[string]*LobbyBoxProperties `ini:"panel"`
		Setup   TextProperties                 `ini:"setup"` // %s
		Stream  TextProperties                 `ini:"stream"`
		Idle    TextProperties                 `ini:"idle"`
		Title   TextProperties                 `ini:"title"`
		Set     TextProperties                 `ini:"set"` // %s, %s: set, round
		P1      TextProperties                 `ini:"p1"`  // %s
		Vs      TextProperties                 `ini:"vs"`
		P2      TextProperties                 `ini:"p2"`      // %s
		P1state TextMapProperties              `ini:"p1state"` // text.waiting, text.ready
		P2state TextMapProperties              `ini:"p2state"`
		Rules   TextProperties                 `ini:"rules"` // %s
		Hint    TextProperties                 `ini:"hint"`
		Check   TextProperties                 `ini:"check"`  // %s: the check code
		Wait    TextProperties                 `ini:"wait"`   // waiting for approval
		Bestof  TextProperties                 `ini:"bestof"` // %d
		Timer   TextProperties                 `ini:"timer"`  // %d, %02d: minutes, seconds
		Swap    TextProperties                 `ini:"swap"`
		Paused  TextProperties                 `ini:"paused"` // %d, %d: the score
		// Under paused: confirm goes on, the extra key sends it to the
		// organiser; text.level when the score is level.
		Resume TextMapProperties `ini:"resume"`
		// The select screen's title during a set: %s, %d, %d (the set's
		// round name, or selectset when it has none; the score).
		Selecttitle LobbyTextOnly `ini:"selecttitle"`
		// The set's label when it has no round name: %s, the set.
		Selectset LobbyTextOnly `ini:"selectset"`
		// text.<reason>: why the last call ended (%s: the set).
		Ended TextMapProperties `ini:"ended"`
	} `ini:"call"`
	// The result screen: both players confirm on their own controllers,
	// by holding a done key for hold frames (0: a press confirms). A key
	// already down when the screen opens counts only after it is let go,
	// so mashing through the end of the fight never confirms.
	Result struct {
		Panel   map[string]*LobbyBoxProperties `ini:"panel"`
		Hold    int32                          `ini:"hold" default:"60"`
		Title   TextProperties                 `ini:"title"` // %s, %d, %d
		P1      TextProperties                 `ini:"p1"`    // %s
		P2      TextProperties                 `ini:"p2"`    // %s
		P1state TextProperties                 `ini:"p1state"`
		P2state TextProperties                 `ini:"p2state"`
		State   LobbyTextMap                   `ini:"state"` // text.waiting, text.holding, text.confirmed
		// Bars that fill while each player holds a done key (coords: the
		// full bar; it fills from x1 towards x2).
		P1bar LobbyBoxProperties `ini:"p1bar"`
		P2bar LobbyBoxProperties `ini:"p2bar"`
		Hint  TextProperties     `ini:"hint"`
		// The font of the hint line when the set went to the organiser
		// (disputed) or the server refused the report, drawn at hint's place
		// (unset: hint's own font).
		Alert    TextProperties `ini:"alert"`
		Sent     LobbyTextOnly  `ini:"sent"` // drawn with hint
		Saved    LobbyTextOnly  `ini:"saved"`
		Refused  LobbyTextOnly  `ini:"refused"`
		Recorded LobbyTextOnly  `ini:"recorded"`
		Disputed LobbyTextOnly  `ini:"disputed"`
	} `ini:"result"`

	// The venue board.
	Board struct {
		Panel    map[string]*LobbyBoxProperties `ini:"panel"`
		Title    TextProperties                 `ini:"title"` // %s
		Phase    TextProperties                 `ini:"phase"` // %s
		Pagetime int32                          `ini:"pagetime" default:"600"`
		// Bracket pages (drawn as tournament.bracket's, without a cursor):
		// at most this many window-sized parts of the brackets, pools or
		// Swiss chart that still have sets to play; 0: none.
		Bracketpages int32 `ini:"bracketpages" default:"3"`
		Live         struct {
			Header       TextProperties         `ini:"header"`
			Pos          [2]float32             `ini:"pos"`
			Spacing      [2]float32             `ini:"spacing"`
			VisibleItems int32                  `ini:"visibleitems" default:"6"`
			Row          LobbyElementProperties `ini:"row"`
			Setup        TextProperties         `ini:"setup"` // %s
			P1           TextProperties         `ini:"p1"`    // %s
			Vs           TextProperties         `ini:"vs"`
			P2           TextProperties         `ini:"p2"`    // %s
			Score        TextProperties         `ini:"score"` // %d, %d
		} `ini:"live"`
		Next struct {
			Header       TextProperties `ini:"header"`
			Pos          [2]float32     `ini:"pos"`
			Spacing      [2]float32     `ini:"spacing"`
			VisibleItems int32          `ini:"visibleitems" default:"6"`
			Round        TextProperties `ini:"round"` // %s
			Pair         TextProperties `ini:"pair"`  // %s, %s
		} `ini:"next"`
		// Recent results: rows drawn as live's.
		Recent struct {
			Header TextProperties `ini:"header"`
			Pos    [2]float32     `ini:"pos"`
		} `ini:"recent"`
		Standings struct {
			Header TextProperties `ini:"header"`
			Pos    [2]float32     `ini:"pos"`
			Place  TextProperties `ini:"place"` // %d
			Name   TextProperties `ini:"name"`  // %s
			Tag    TextProperties `ini:"tag"`   // %s
		} `ini:"standings"`
		Waiting LobbyTextOnly `ini:"waiting"` // %d minutes, in live's score column
		// The live score of a set being played (%d, %d), in live's score
		// column.
		Games LobbyTextOnly  `ini:"games"`
		Empty TextProperties `ini:"empty"`
	} `ini:"board"`

	// The organiser (TO) menu: texts only, drawn in settings.*'s style;
	// confirm on a value cycles it.
	Organiser struct {
		Title LobbyTextOnly `ini:"title"`
		// Items: attention, calls, setups, players, event, schedule,
		// series, checkin, autocall, callnext, start, redraw, board, site,
		// delete, back.
		Menu struct {
			Itemname map[string]string `ini:"itemname"`
		} `ini:"menu"`
		Info LobbyTextMap `ini:"info"` // text.<item>
		// The values the organiser's screens show: valuename.signup.<mode>,
		// valuename.setup_mode.<mode>, valuename.stream_takes.<mode> and
		// the single values below.
		Valuename struct {
			Signup      map[string]string `ini:"signup"`
			SetupMode   map[string]string `ini:"setup_mode"`
			StreamTakes map[string]string `ini:"stream_takes"`
			On          string            `ini:"on"`
			Off         string            `ini:"off"`
			Open        string            `ini:"open"`
			Closed      string            `ini:"closed"`
			Online      string            `ini:"online"`
			Offline     string            `ini:"offline"`
			Pending     string            `ini:"pending"`
			Any         string            `ini:"any"`
			Bestof      string            `ini:"bestof"`  // %d
			Topcut      string            `ini:"topcut"`  // %d
			Minutes     string            `ini:"minutes"` // %d
			Number      string            `ini:"number"`  // %d
			Seed        string            `ini:"seed"`    // %d
			// valuename.play.<off|all|overflow> (online_calls) and
			// valuename.host.<a|b>.
			Play map[string]string `ini:"play"`
			Host map[string]string `ini:"host"`
		} `ini:"valuename"`
		Action  LobbyTextMap `ini:"action"`  // text.<action>
		Setting LobbyTextMap `ini:"setting"` // text.<event setting>
		Row     LobbyTextMap `ini:"row"`     // text.<row kind>
		// text.<kind>: the online attention rows (claimed, noconnect,
		// noresult, conflict, unlinked).
		Attention LobbyTextMap `ini:"attention"`
	} `ini:"organiser"`
	// NEW TOURNAMENT: text.title and the items' names.
	Create LobbyTextMap `ini:"create"`

	// Online sets (phase 3). The online call panel takes the place of the
	// next set's box on the event screen (event.next's pos and bg; its
	// round and opponent lines stay); offsets are from event.next.pos.
	Online struct {
		Title   TextProperties `ini:"title"`
		Ready   TextProperties `ini:"ready"`
		Here    TextProperties `ini:"here"`
		Waiting TextProperties `ini:"waiting"` // %s: the player not ready
		Late    TextProperties `ini:"late"`    // %d, %02d: minutes, seconds to the no-show
		Joining TextProperties `ini:"joining"`
		Failed  TextProperties `ini:"failed"`
		// The setup column of an online set (board, sets, calls).
		Setup LobbyTextOnly `ini:"setup"`
	} `ini:"online"`
	// The claim panel (in the same place) and the screen after an online
	// set.
	Claim struct {
		Theirs     TextProperties `ini:"theirs"`     // %d, %d: the claimed games
		Theirslost TextProperties `ini:"theirslost"` // %d, %d
		Counts     TextProperties `ini:"counts"`     // %d: seconds until it counts
		Waiting    TextProperties `ini:"waiting"`
		Recorded   TextProperties `ini:"recorded"`
		Disputed   TextProperties `ini:"disputed"`
		Saved      TextProperties `ini:"saved"`
		Conflict   TextProperties `ini:"conflict"`
	} `ini:"claim"`
	// A hidden opponent's name.
	Hidden LobbyTextOnly `ini:"hidden"`
	// Bracket sites (phase 3b): the board's credit line (%s: the site's
	// name) and name.<site> (startgg, challonge).
	Site struct {
		Credit TextProperties    `ini:"credit"`
		Name   map[string]string `ini:"name"`
	} `ini:"site"`

	// Yes/no questions: text.<question>, text.yes, text.no; the items
	// item.spacing apart from item's offset.
	Ask struct {
		TextMapProperties
		Overlay OverlayProperties `ini:"overlay"`
		Item    struct {
			TextProperties
			Spacing [2]float32     `ini:"spacing"`
			Active  TextProperties `ini:"active"`
		} `ini:"item"`
	} `ini:"ask"`
}

type LobbyInfoProperties struct {
	// Coordinate space of every lobby position, offset and box. An element
	// may still set its own localcoord.
	Localcoord [2]int32       `ini:"localcoord"`
	FadeIn     FadeProperties `ini:"fadein"`
	FadeOut    FadeProperties `ini:"fadeout"`
	Cursor     struct {
		Move struct {
			Snd [2]int32 `ini:"snd" default:"-1,0"`
		} `ini:"move"`
		Done struct {
			Snd [2]int32 `ini:"snd" default:"-1,0"`
		} `ini:"done"`
	} `ini:"cursor"`
	Cancel struct {
		Snd [2]int32 `ini:"snd" default:"-1,0"`
	} `ini:"cancel"`
	// event.snd.<event>: join, leave, ready, chat, match, error.
	Event struct {
		Snd map[string][2]int32 `ini:"snd" default:"-1,0" keyfirst:"true"`
	} `ini:"event"`
	// Full-screen status while waiting on the server: text.<status>.
	Status struct {
		TextMapProperties
		Overlay OverlayProperties `ini:"overlay"`
	} `ini:"status"`
	TextInput TextInputProperties `ini:"textinput"`
	// valuename.<value>: display names of formats and setting values.
	Valuename map[string]string `ini:"valuename"`
	// message.<key>: texts shown in the warning box (nameinvalid, namefont,
	// namefailed, watchfailed, watchcontent).
	Message  map[string]string       `ini:"message"`
	Browser  LobbyBrowserProperties  `ini:"browser"`
	Settings LobbySettingsProperties `ini:"settings"`
	// matchsettings: before a P2P host or a quick match search.
	MatchSettings LobbyMatchSettingsProperties `ini:"matchsettings"`
	Room          LobbyRoomProperties          `ini:"room"`
	Rankings      LobbyRankingsProperties      `ini:"rankings"`
	Tournament    LobbyTournamentProperties    `ini:"tournament"`
	// serverpicker: the popup that chooses a server before an online mode.
	ServerPicker LobbyServerPickerProperties `ini:"serverpicker"`
}
