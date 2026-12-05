package main

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The default screenpack's tournament keys load: the engine's usual menu
// keys with the extra key apart, the items in order, every text the
// screens draw, and the title item commented out like onlinerankings.
func TestDefaultMotifTournament(t *testing.T) {
	li := defaultLobbyInfo(t)
	tr := li.Tournament
	m := tr.Menu
	if !reflect.DeepEqual(m.Done.Key, []string{"a", "b", "c", "x", "y", "z"}) || !reflect.DeepEqual(m.Cancel.Key, []string{"m"}) ||
		!reflect.DeepEqual(m.Extra.Key, []string{"s"}) || !reflect.DeepEqual(m.Next.Key, []string{"D"}) || !reflect.DeepEqual(m.Previous.Key, []string{"U"}) {
		t.Errorf("menu keys done %q cancel %q extra %q next %q previous %q", m.Done.Key, m.Cancel.Key, m.Extra.Key, m.Next.Key, m.Previous.Key)
	}
	if slices.Contains(m.Done.Key, "s") {
		t.Error("the extra key s is also a done key")
	}
	if len(m.Add.Key) != 0 || len(m.Subtract.Key) != 0 {
		t.Errorf("the vertical menu has left/right keys: %q %q", m.Add.Key, m.Subtract.Key)
	}
	for _, item := range []string{"signup", "leave", "checkin", "sets", "standings", "rules", "setup", "board", "organiser", "back"} {
		if m.Itemname[item] == "" {
			t.Errorf("tournament.menu.itemname.%s is missing", item)
		}
		if tr.Info.Text[item] == "" {
			t.Errorf("tournament.info.text.%s is missing", item)
		}
	}
	if m.Itemname["setup"] != "USE AS SETUP" || m.Itemname["leave"] != "LEAVE" {
		t.Errorf("setup %q leave %q", m.Itemname["setup"], m.Itemname["leave"])
	}
	for _, item := range []string{"attention", "calls", "setups", "players", "event", "checkin", "autocall", "callnext", "start", "redraw", "board", "back"} {
		if tr.Organiser.Menu.Itemname[item] == "" {
			t.Errorf("tournament.organiser.menu.itemname.%s is missing", item)
		}
		if tr.Organiser.Info.Text[item] == "" {
			t.Errorf("tournament.organiser.info.text.%s is missing", item)
		}
	}
	ov := tr.Organiser.Valuename
	if ov.Signup["closed"] != "CLOSED" || ov.Signup["request"] != "ON REQUEST" || ov.Signup["open"] != "OPEN" ||
		ov.SetupMode["approve"] == "" || ov.SetupMode["open"] == "" || ov.StreamTakes["any"] == "" || ov.StreamTakes["marked"] == "" {
		t.Errorf("organiser values %+v", ov)
	}
	for name, v := range map[string]string{"on": ov.On, "off": ov.Off, "online": ov.Online, "offline": ov.Offline, "bestof": ov.Bestof,
		"topcut": ov.Topcut, "minutes": ov.Minutes, "number": ov.Number, "seed": ov.Seed, "open": ov.Open, "closed": ov.Closed} {
		if v == "" {
			t.Errorf("tournament.organiser.valuename.%s is missing", name)
		}
	}
	for _, key := range []string{"call", "uncall", "hold", "mark", "noshowp1", "noshowp2", "restart", "report", "confirm_a", "confirm_b",
		"approve", "number", "rename", "stream", "pause", "remove", "add", "link", "refuse", "checkin", "seed", "dq", "undo", "override"} {
		if tr.Organiser.Action.Text[key] == "" {
			t.Errorf("tournament.organiser.action.text.%s is missing", key)
		}
	}
	for _, f := range []string{"single", "double", "pools", "swiss"} {
		if tr.Format.Text[f] == "" {
			t.Errorf("tournament.format.text.%s is missing", f)
		}
	}
	for _, s := range []string{"notentered", "requested", "checkin", "checkedin", "waiting", "called", "playing", "eliminated", "finished"} {
		if tr.Event.Status.Text[s] == "" {
			t.Errorf("tournament.event.status.text.%s is missing", s)
		}
	}
	if _, ok := tr.Event.Status.Text["signup"]; ok {
		t.Error("tournament.event.status.text.signup is back")
	}
	for _, s := range []string{"called", "ahead", "waiting", "eliminated", "champion", "none"} {
		if tr.Event.Next.Text[s] == "" {
			t.Errorf("tournament.event.next.text.%s is missing", s)
		}
	}
	for _, r := range []string{"recorded", "organiser", "disputed", "uncalled", "removed", "changed"} {
		if tr.Call.Ended.Text[r] == "" {
			t.Errorf("tournament.call.ended.text.%s is missing", r)
		}
	}
	c := tr.Call
	if c.Check.Text != "CHECK %s" || c.Timer.Text != "WAITING %d MIN %02d" || c.Selecttitle.Text != "SET %s  %d-%d" || c.Paused.Text != "SET PAUSED %d-%d" ||
		c.Bestof.Text != "BEST OF %d" || c.Wait.Text == "" || c.Swap.Text == "" {
		t.Errorf("call texts %+v", c)
	}
	r := tr.Result
	if r.Title.Text != "%s WINS %d-%d" || r.State.Text["waiting"] == "" || r.State.Text["confirmed"] == "" || r.Sent.Text == "" ||
		r.Saved.Text == "" || r.Refused.Text == "" || r.Recorded.Text == "" || r.Disputed.Text == "" || r.Hint.Text == "" {
		t.Errorf("result texts %+v", r)
	}
	b := tr.Board
	if b.Pagetime != 600 || b.Recent.Header.Text == "" || b.Standings.Header.Text == "" || b.Waiting.Text != "WAITING %d MIN" {
		t.Errorf("board %+v", b)
	}
	for _, s := range []string{"playing", "done", "pending", "ready", "called", "disputed"} {
		if tr.Sets.State.Text[s] == "" {
			t.Errorf("tournament.sets.state.text.%s is missing", s)
		}
	}
	for _, q := range []string{"yes", "no", "leave", "setup", "leavesetup", "dispute", "sendset", "start", "redraw"} {
		if tr.Ask.Text[q] == "" {
			t.Errorf("tournament.ask.text.%s is missing", q)
		}
	}
	for _, key := range []string{"tournaments", "tournament", "tournamentsend", "tournamentsetup"} {
		if li.Status.Text[key] == "" {
			t.Errorf("status.text.%s is missing", key)
		}
	}
	for _, key := range []string{"entrant", "setupname", "setupjoin", "tournamentname"} {
		if li.TextInput.Text[key] == "" {
			t.Errorf("textinput.text.%s is missing", key)
		}
	}
	for _, key := range []string{"tournamentoff", "tournamentjoined", "tournamentrequested", "tournamentclosed", "tournamentfull"} {
		if li.Message[key] == "" {
			t.Errorf("message.%s is missing", key)
		}
	}
	if !strings.Contains(string(defaultMotif), "\t;menu.itemname.onlinetournaments = TOURNAMENTS\n") {
		t.Error("no commented onlinetournaments item")
	}
}

// The default layout fits the 320x240 screen: list, sets and board rows
// end inside it and above the bottom line (the info line, the event's
// status panel), and the boxes stay on screen.
func TestDefaultMotifTournamentLayout(t *testing.T) {
	tr := defaultLobbyInfo(t).Tournament
	inside := func(what string, x1, y1, x2, y2 float32) {
		if x1 < 0 || y1 < 0 || x2 > 320 || y2 > 240 {
			t.Errorf("%s (%v,%v)-(%v,%v) leaves the 320x240 screen", what, x1, y1, x2, y2)
		}
	}
	bottom := tr.Info.Offset[1] - 6 // the info line's top (a 4x6 font)
	l := tr.List
	last := l.Pos[1] + float32(l.VisibleItems-1)*l.Spacing[1]
	if end := last + float32(l.Row.Box.Coords[3]); end >= bottom {
		t.Errorf("list rows end at y=%v, the info line starts at %v", end, bottom)
	}
	inside("list box", l.Pos[0]+float32(l.Box.Coords[0]), l.Pos[1]+float32(l.Box.Coords[1]), l.Pos[0]+float32(l.Box.Coords[2]), l.Pos[1]+float32(l.Box.Coords[3]))
	d := tr.Detail
	inside("detail box", d.Pos[0]+float32(d.Box.Coords[0]), d.Pos[1]+float32(d.Box.Coords[1]), d.Pos[0]+float32(d.Box.Coords[2]), d.Pos[1]+float32(d.Box.Coords[3]))
	if l.Pos[0]+float32(l.Box.Coords[2]) >= d.Pos[0]+float32(d.Box.Coords[0]) {
		t.Error("the list's box overlaps the detail box")
	}
	s := tr.Sets
	last = s.Pos[1] + float32(s.VisibleItems-1)*s.Spacing[1]
	if end := last + float32(s.Row.Box.Coords[3]); end >= bottom {
		t.Errorf("set rows end at y=%v, the info line starts at %v", end, bottom)
	}
	inside("sets box", s.Pos[0]+float32(s.Box.Coords[0]), s.Pos[1]+float32(s.Box.Coords[1]), s.Pos[0]+float32(s.Box.Coords[2]), s.Pos[1]+float32(s.Box.Coords[3]))
	// The event menu ends above the status panel; the next set's box is
	// right of the menu's cursor and on screen.
	ev := tr.Event
	status := ev.Panel["status"]
	if status == nil {
		t.Fatal("no event status panel")
	}
	menuEnd := tr.Menu.Pos[1] + float32(tr.Menu.Window.VisibleItems-1)*tr.Menu.Item.Spacing[1]
	if menuEnd >= float32(status.Coords[1]) {
		t.Errorf("event menu ends at y=%v, the status panel starts at %v", menuEnd, status.Coords[1])
	}
	nb := ev.Next.Bg.Box.Coords
	inside("next set box", ev.Next.Pos[0]+float32(nb[0]), ev.Next.Pos[1]+float32(nb[1]), ev.Next.Pos[0]+float32(nb[2]), ev.Next.Pos[1]+float32(nb[3]))
	if tr.Menu.Pos[0]+float32(tr.Menu.BoxCursor.Coords[2]) >= ev.Next.Pos[0]+float32(nb[0]) {
		t.Error("the event menu's cursor overlaps the next set's box")
	}
	if ev.Next.Pos[1]+float32(nb[3]) >= float32(status.Coords[1]) {
		t.Error("the next set's box reaches the status panel")
	}
	// Board: the setups' rows end above UP NEXT, which ends on screen.
	b := tr.Board
	liveEnd := b.Live.Pos[1] + float32(b.Live.VisibleItems-1)*b.Live.Spacing[1] + float32(b.Live.Row.Box.Coords[3])
	if liveEnd >= b.Next.Header.Offset[1]-6 {
		t.Errorf("board rows end at y=%v, UP NEXT is at %v", liveEnd, b.Next.Header.Offset[1])
	}
	if end := b.Next.Pos[1] + float32(b.Next.VisibleItems-1)*b.Next.Spacing[1]; end > 240 {
		t.Errorf("up next ends at y=%v", end)
	}
	inside("board row", b.Live.Pos[0]+float32(b.Live.Row.Box.Coords[0]), b.Live.Pos[1]+float32(b.Live.Row.Box.Coords[1]), b.Live.Pos[0]+float32(b.Live.Row.Box.Coords[2]), liveEnd)
	for name, p := range map[string]*LobbyBoxProperties{"call": tr.Call.Panel["a"], "result": tr.Result.Panel["a"]} {
		if p == nil {
			t.Fatalf("no %s panel", name)
		}
		inside(name+" panel", float32(p.Coords[0]), float32(p.Coords[1]), float32(p.Coords[2]), float32(p.Coords[3]))
	}
	// Recent results (8 rows) and standings (8 rows) fit too.
	if end := b.Recent.Pos[1] + 7*b.Live.Spacing[1]; end > bottom {
		t.Errorf("recent results end at y=%v", end)
	}
}

// The menus' order and hiding follow the INI, as in [Title Info]: the
// defaults in their order, and an empty itemname hides an item.
func TestTournamentMenuOrder(t *testing.T) {
	defs := collectMenuOrderEntries(defaultMotifINI(t), "Lobby Info", "tournament.menu.itemname.")
	final, _ := menuItemOrder(nil, defs)
	if want := []string{"signup", "leave", "checkin", "sets", "standings", "rules", "setup", "board", "organiser", "back"}; !reflect.DeepEqual(final, want) {
		t.Errorf("event menu %v, want %v", final, want)
	}
	odefs := collectMenuOrderEntries(defaultMotifINI(t), "Lobby Info", "tournament.organiser.menu.itemname.")
	ofinal, _ := menuItemOrder(nil, odefs)
	if want := []string{"attention", "calls", "setups", "players", "event", "checkin", "autocall", "callnext", "start", "redraw", "board", "back"}; !reflect.DeepEqual(ofinal, want) {
		t.Errorf("organiser menu %v, want %v", ofinal, want)
	}
	user := collectMenuOrderEntries(menuOrderINI(t, "[Lobby Info]\ntournament.menu.itemname.board =\ntournament.menu.itemname.back = BACK\ntournament.menu.itemname.sets = SETS\n"),
		"Lobby Info", "tournament.menu.itemname.")
	got, _ := menuItemOrder(user, defs)
	if slices.Contains(got, "board") {
		t.Errorf("an empty name does not hide board: %v", got)
	}
	if i, j := slices.Index(got, "back"), slices.Index(got, "sets"); i < 0 || j < 0 || i > j {
		t.Errorf("the screenpack's order is not kept: %v", got)
	}
}

// Every round name the server gives (round_info's keys) has a text.
func TestTournamentRoundTexts(t *testing.T) {
	texts := defaultLobbyInfo(t).Tournament.Round.Text
	core, err := os.ReadFile("../nakama/modules/ikemen_tournament_core.lua")
	if err != nil {
		t.Skip(err)
	}
	keys := []string{"pool", "swiss", "grand_final", "grand_final_reset", "round", "winners", "losers"}
	m := regexp.MustCompile(`local ROUNDS_LEFT = \{([^}]*)\}`).FindSubmatch(core)
	if m == nil {
		t.Fatal("ROUNDS_LEFT not found in the core")
	}
	for _, q := range regexp.MustCompile(`"([a-z_]+)"`).FindAllSubmatch(m[1], -1) {
		name := string(q[1])
		keys = append(keys, name, "winners_"+name, "losers_"+name)
	}
	for _, k := range keys {
		if texts[k] == "" {
			t.Errorf("tournament.round.text.%s is missing", k)
		}
	}
	for _, k := range []string{"pool", "swiss", "round", "winners", "losers"} {
		if !strings.Contains(texts[k], "%d") {
			t.Errorf("tournament.round.text.%s = %q has no %%d", k, texts[k])
		}
	}
}
