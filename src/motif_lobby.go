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
// and, with only its matching item, before a ranked search (onlineranked):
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
	// or valuename.matchopen), rounds, time, life, speed, draws, autoguard,
	// guardbreak, dizzy, redlife, confirm, back. Order and hiding follow the
	// INI; an empty itemname.confirm turns the screen off (hosting and
	// searching start at once, with the host's options and Any rules, as
	// before; ranked searches near the player's level), an empty
	// itemname.matching the ranked screen alone.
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
	// Menu items: ready, chat, settings, start, autowatch, watch, players,
	// leave. autowatch shows valuename.watchauto or valuename.watchoff.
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
	List  struct {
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
	} `ini:"info"`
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
}
