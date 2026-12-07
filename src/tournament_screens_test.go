package main

import (
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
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
	for _, s := range []string{"notentered", "watching", "requested", "checkin", "checkedin", "waiting", "called", "playing", "eliminated", "finished"} {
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
	if c.Check.Text != "CHECK %s" || c.Timer.Text != "WAITING %d MIN %02d" || c.Selecttitle.Text != "%s  %d-%d" || c.Selectset.Text != "SET %s" || c.Paused.Text != "SET PAUSED %d-%d" ||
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
	for _, key := range []string{"tournamentoff", "tournamentjoined", "tournamentrequested", "tournamentclosed", "tournamentfull", "tournamentrunning"} {
		if li.Message[key] == "" {
			t.Errorf("message.%s is missing", key)
		}
	}
	if !strings.Contains(string(defaultMotif), "\t;menu.itemname.onlinetournaments = TOURNAMENTS\n") {
		t.Error("no commented onlinetournaments item")
	}

	// Phase 3: online sets and bracket sites (spec section 7).
	on := tr.Online
	for key, got := range map[string]string{
		"online.title": on.Title.Text, "online.ready": on.Ready.Text, "online.here": on.Here.Text,
		"online.waiting": on.Waiting.Text, "online.late": on.Late.Text, "online.joining": on.Joining.Text,
		"online.failed": on.Failed.Text, "online.setup": on.Setup.Text,
	} {
		want := map[string]string{
			"online.title": "YOUR SET IS CALLED", "online.ready": "PRESS CONFIRM WHEN READY", "online.here": "READY",
			"online.waiting": "WAITING FOR %s", "online.late": "NO-SHOW IN %d MIN %02d", "online.joining": "JOINING THE SET...",
			"online.failed": "CANNOT CONNECT. PRESS CONFIRM TO TRY AGAIN", "online.setup": "ONLINE",
		}[key]
		if got != want {
			t.Errorf("tournament.%s.text = %q, want %q", key, got, want)
		}
	}
	cl := tr.Claim
	for key, c := range map[string][2]string{
		"theirs":     {cl.Theirs.Text, "OPPONENT CLAIMED A WIN %d-%d"},
		"theirslost": {cl.Theirslost.Text, "OPPONENT CLAIMED A LOSS %d-%d"},
		"counts":     {cl.Counts.Text, "COUNTS IN %d SECONDS"},
		"waiting":    {cl.Waiting.Text, "WAITING FOR YOUR OPPONENT"},
		"recorded":   {cl.Recorded.Text, "RECORDED"},
		"disputed":   {cl.Disputed.Text, "DISPUTED, THE ORGANISER DECIDES"},
		"saved":      {cl.Saved.Text, "SAVED, WILL SEND"},
		"conflict":   {cl.Conflict.Text, `THE SERVER HAS ANOTHER RESULT.\nASK THE ORGANISER`},
	} {
		if c[0] != c[1] {
			t.Errorf("tournament.claim.%s.text = %q, want %q", key, c[0], c[1])
		}
	}
	if m.Itemname["confirmclaim"] != "CONFIRM" || m.Itemname["problem"] != "REPORT A PROBLEM" ||
		tr.Info.Text["confirmclaim"] == "" || tr.Info.Text["problem"] == "" {
		t.Errorf("claim items %q %q", m.Itemname["confirmclaim"], m.Itemname["problem"])
	}
	if tr.Hidden.Text != "???" || tr.Board.Games.Text != "%d-%d" {
		t.Errorf("hidden %q games %q", tr.Hidden.Text, tr.Board.Games.Text)
	}
	if !reflect.DeepEqual(ov.Play, map[string]string{"off": "VENUE", "all": "ONLINE", "overflow": "SETUPS FIRST"}) ||
		!reflect.DeepEqual(ov.Host, map[string]string{"a": "TOP", "b": "BOTTOM"}) {
		t.Errorf("play %v host %v", ov.Play, ov.Host)
	}
	for key, want := range map[string]string{"resetsession": "RESET SESSION", "confirmclaim": "CONFIRM CLAIM", "dismiss": "DISMISS"} {
		if got := tr.Organiser.Action.Text[key]; got != want {
			t.Errorf("tournament.organiser.action.text.%s = %q, want %q", key, got, want)
		}
	}
	for key, want := range map[string]string{
		"claimed": "%s CLAIMED SET %s", "noconnect": "SET %s CANNOT CONNECT", "noresult": "SET %s ENDED WITH NO RESULT",
		"conflict": "SET %s HAS A LATE CLAIM", "unlinked": "%s HAS NO ACCOUNT",
	} {
		if got := tr.Organiser.Attention.Text[key]; got != want {
			t.Errorf("tournament.organiser.attention.text.%s = %q, want %q", key, got, want)
		}
	}
	if tr.Round.Text["site"] != "%s" || tr.Site.Credit.Text != "BRACKET ON %s" || tr.Site.Name["startgg"] != "START.GG" ||
		tr.Site.Name["challonge"] != "CHALLONGE" || tr.Organiser.Menu.Itemname["site"] != "BRACKET SITE" ||
		tr.Organiser.Info.Text["site"] == "" {
		t.Errorf("site keys: round %q credit %q names %v item %q", tr.Round.Text["site"], tr.Site.Credit.Text, tr.Site.Name,
			tr.Organiser.Menu.Itemname["site"])
	}
	for key, want := range map[string]string{"sitetoken": "PASTE THE API TOKEN", "siteref": "ENTER THE EVENT LINK"} {
		if got := li.TextInput.Text[key]; got != want {
			t.Errorf("textinput.text.%s = %q, want %q", key, got, want)
		}
	}
	// Every phase 3 key is written out (defaultLobbyInfo does not apply
	// struct defaults): each panel line has its font and offset.
	ini := string(defaultMotif)
	for _, line := range []string{"title", "ready", "here", "waiting", "late", "joining", "failed"} {
		for _, part := range []string{"font", "offset", "text"} {
			if !strings.Contains(ini, "\ttournament.online."+line+"."+part+" = ") {
				t.Errorf("tournament.online.%s.%s is not written out", line, part)
			}
		}
	}
	for _, line := range []string{"theirs", "theirslost", "counts", "waiting", "recorded", "disputed", "saved", "conflict"} {
		for _, part := range []string{"font", "offset", "text"} {
			if !strings.Contains(ini, "\ttournament.claim."+line+"."+part+" = ") {
				t.Errorf("tournament.claim.%s.%s is not written out", line, part)
			}
		}
	}
}

// Phase 4 (start times and series): the default screenpack loads the time
// texts, the list's SERIES row and the detail and event lines, the series
// screen in the geometry of sets, and the new menu, ask, create and
// organiser texts. Every element is written out with its font and offset.
func TestDefaultMotifTournamentSchedule(t *testing.T) {
	li := defaultLobbyInfo(t)
	tr := li.Tournament
	tm := tr.Time.Text
	for key, want := range map[string]string{
		"date": "{wd} {d} {mon} {hh}:{mi}", "short": "{d} {mon}", "day": "{wd} {d} {mon}", "days": "IN %dD %dH",
		"hours": "IN %dH %02dM", "minutes": "IN %d MIN", "due": "STARTING", "late": "LATE",
		"wday1": "SUN", "wday7": "SAT", "mon1": "JAN", "mon12": "DEC",
	} {
		if tm[key] != want {
			t.Errorf("tournament.time.text.%s = %q, want %q", key, tm[key], want)
		}
	}
	for i := 1; i <= 7; i++ {
		if tm["wday"+strconv.Itoa(i)] == "" {
			t.Errorf("tournament.time.text.wday%d is missing", i)
		}
	}
	for i := 1; i <= 12; i++ {
		if tm["mon"+strconv.Itoa(i)] == "" {
			t.Errorf("tournament.time.text.mon%d is missing", i)
		}
	}
	if tr.List.Series.Text != "SERIES" || tr.List.Series.Offset != tr.List.New.Offset || tr.List.Series.Font != tr.List.New.Font {
		t.Errorf("list.series %+v, list.new %+v", tr.List.Series, tr.List.New)
	}
	d := tr.Detail
	if d.When.Text != "%s" || d.When.Offset != [2]float32{0, 30} || d.Series.Text != "%s" || d.Series.Offset != [2]float32{0, 38} ||
		d.Rules.Offset != [2]float32{0, 48} || d.Bestof.Offset != [2]float32{0, 100} {
		t.Errorf("detail when %v series %v rules %v bestof %v", d.When.Offset, d.Series.Offset, d.Rules.Offset, d.Bestof.Offset)
	}
	// The detail lines stay in order and inside the panel's box.
	if !(d.You.Offset[1] < d.When.Offset[1] && d.When.Offset[1] < d.Series.Offset[1] && d.Series.Offset[1] < d.Rules.Offset[1] &&
		d.Rules.Offset[1] < d.Bestof.Offset[1] && d.Bestof.Offset[1] < float32(d.Box.Coords[3])) {
		t.Errorf("detail lines out of order: you %v when %v series %v rules %v bestof %v box %v", d.You.Offset, d.When.Offset,
			d.Series.Offset, d.Rules.Offset, d.Bestof.Offset, d.Box.Coords)
	}
	ev := tr.Event
	if ev.When.Text != "%s" || ev.When.Offset[0] != ev.Phase.Offset[0] || ev.When.Offset[1] <= ev.Phase.Offset[1] ||
		ev.When.Offset[1] > float32(ev.Panel["header"].Coords[3]) {
		t.Errorf("event.when at %v (phase %v, header %v)", ev.When.Offset, ev.Phase.Offset, ev.Panel["header"].Coords)
	}
	if ev.Status.Text["due"] != "%s, WAITING FOR THE ORGANISER" {
		t.Errorf("status.text.due %q", ev.Status.Text["due"])
	}
	if ev.Status.Text["scheduled"] != "STARTS %s" || tr.Filter.Text["upcoming"] != "SHOWING UPCOMING" {
		t.Errorf("scheduled %q upcoming %q", ev.Status.Text["scheduled"], tr.Filter.Text["upcoming"])
	}
	if tr.Menu.Itemname["series"] != "SERIES" || tr.Info.Text["series"] == "" {
		t.Errorf("event menu series %q, info %q", tr.Menu.Itemname["series"], tr.Info.Text["series"])
	}
	o := tr.Organiser
	for key, want := range map[string]string{"schedule": "SCHEDULE", "series": "SERIES", "delete": "DELETE"} {
		if o.Menu.Itemname[key] != want || o.Info.Text[key] == "" {
			t.Errorf("organiser item %s = %q (info %q), want %q", key, o.Menu.Itemname[key], o.Info.Text[key], want)
		}
	}
	for key, want := range map[string]string{"starts": "START TIME", "checkin_minutes": "CHECK-IN WINDOW", "series": "SERIES"} {
		if o.Setting.Text[key] != want {
			t.Errorf("tournament.organiser.setting.text.%s = %q, want %q", key, o.Setting.Text[key], want)
		}
	}
	for _, key := range []string{"schedule", "linkseries", "leaveseries", "delete"} {
		if o.Action.Text[key] == "" {
			t.Errorf("tournament.organiser.action.text.%s is missing", key)
		}
	}
	// action.text.link stays the sign-up request's LINK TO %s.
	if o.Action.Text["link"] != "LINK TO %s" {
		t.Errorf("tournament.organiser.action.text.link = %q", o.Action.Text["link"])
	}
	for key, want := range map[string]string{
		"starts": "START TIME", "checkin": "CHECK-IN", "series": "SERIES", "none": "NONE", "newseries": "NEW SERIES",
		"day": "DAY", "hour": "HOUR", "minute": "MINUTE", "nostart": "NO START TIME", "save": "SAVE",
	} {
		if tr.Create.Text[key] != want {
			t.Errorf("tournament.create.text.%s = %q, want %q", key, tr.Create.Text[key], want)
		}
	}
	for _, q := range []string{"delete", "deleteagain", "unlink", "deleteseries"} {
		if tr.Ask.Text[q] == "" {
			t.Errorf("tournament.ask.text.%s is missing", q)
		}
	}
	if li.Message["tournamenthostrunning"] != "THE HOST MUST FINISH %s FIRST." {
		t.Errorf("tournamenthostrunning %q", li.Message["tournamenthostrunning"])
	}
	if li.TextInput.Text["seriesname"] == "" || li.Status.Text["tournamentseries"] == "" ||
		li.Message["tournamentrunning"] != "FINISH YOUR RUNNING TOURNAMENT FIRST." {
		t.Errorf("seriesname %q, tournamentseries %q, tournamentrunning %q", li.TextInput.Text["seriesname"],
			li.Status.Text["tournamentseries"], li.Message["tournamentrunning"])
	}

	se := tr.Series
	for key, c := range map[string][2]string{
		"title": {se.Title.Text, "%s"}, "count": {se.Count.Text, "%d EVENTS"}, "info": {se.Info.Text, "%s"},
		"rank": {se.Rank.Text, "%d"}, "name": {se.Name.Text, "%s"}, "tag": {se.Tag.Text, "%s"},
		"points": {se.Points.Text, "%d PTS"}, "events": {se.Events.Text, "%d"}, "eventname": {se.EventName.Text, "%s"},
		"eventwhen": {se.EventWhen.Text, "%s"},
	} {
		if c[0] != c[1] {
			t.Errorf("tournament.series.%s.text = %q, want %q", key, c[0], c[1])
		}
	}
	for _, key := range []string{"standings", "events", "all", "mine"} {
		if se.Filter.Text[key] == "" {
			t.Errorf("tournament.series.filter.text.%s is missing", key)
		}
	}
	for _, key := range []string{"open", "running", "finished"} {
		if se.EventState.Text[key] == "" {
			t.Errorf("tournament.series.eventstate.text.%s is missing", key)
		}
	}
	for key, want := range map[string]string{
		"new": "NEW SERIES", "organiser": "ORGANISER", "rename": "RENAME", "points": "POINTS", "best": "COUNT BEST",
		"add": "ADD EVENT", "remove": "REMOVE EVENT", "delete": "DELETE SERIES", "points_standard": "STANDARD",
		"points_flat": "FLAT", "points_winner": "WINNER ONLY", "points_custom": "CUSTOM", "best_all": "ALL", "place": "%d",
		"result": "%s/%d", "dropped": "(%s)",
	} {
		if se.Text[key] != want {
			t.Errorf("tournament.series.text.%s = %q, want %q", key, se.Text[key], want)
		}
	}
	// The series screen has the sets screen's geometry, so the rows fit as
	// theirs do.
	sets := tr.Sets
	if se.Pos != sets.Pos || se.Spacing != sets.Spacing || se.VisibleItems != 9 || se.Box.Coords != sets.Box.Coords ||
		se.Row.Box.Coords != sets.Row.Box.Coords || se.Self.Box.Coords != sets.Self.Box.Coords ||
		se.Active.Box.Coords != sets.Active.Box.Coords || !se.Row.Box.Visible || !se.Active.Box.Visible {
		t.Errorf("series geometry %+v, sets %+v", se, sets)
	}
	if se.Empty.Text == "" {
		t.Error("tournament.series.empty.text is missing")
	}
	// No event or series region (owner decision of 2026-12-06).
	ini := string(defaultMotif)
	for _, key := range []string{"tournament.create.text.region", "tournament.organiser.setting.text.region", "tournament.series.text.region"} {
		if strings.Contains(ini, key) {
			t.Errorf("%s is in the default screenpack", key)
		}
	}
	// Every element is written out (defaultLobbyInfo does not apply struct
	// defaults).
	for _, el := range []string{"list.series", "detail.when", "detail.series", "event.when", "series.title", "series.count",
		"series.filter", "series.info", "series.rank", "series.name", "series.tag", "series.events", "series.points",
		"series.eventname", "series.eventwhen", "series.eventstate", "series.empty"} {
		for _, part := range []string{"font", "offset"} {
			if !strings.Contains(ini, "\ttournament."+el+"."+part+" = ") {
				t.Errorf("tournament.%s.%s is not written out", el, part)
			}
		}
	}
}

// The online call and claim panels fit the next set's box, which fits the
// 320x240 screen: every line, at its widest (a 16-character name, two-digit
// numbers), starts and ends inside the box. A 4x6 character is at most 5
// pixels wide and a 6x9 one 7, and a line 7 pixels high.
func TestDefaultMotifTournamentOnlineLayout(t *testing.T) {
	tr := defaultLobbyInfo(t).Tournament
	fonts := map[string]string{}
	for _, line := range strings.Split(NormalizeNewlines(string(defaultMotif)), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if ok && strings.HasPrefix(k, "tournament.") && strings.HasSuffix(k, ".font") {
			fonts[strings.TrimSuffix(k, ".font")] = strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	next := tr.Event.Next
	box := next.Bg.Box.Coords
	bx1, by1 := next.Pos[0]+float32(box[0]), next.Pos[1]+float32(box[1])
	bx2, by2 := next.Pos[0]+float32(box[2]), next.Pos[1]+float32(box[3])
	if bx1 < 0 || by1 < 0 || bx2 > 320 || by2 > 240 {
		t.Fatalf("the next set's box (%v,%v)-(%v,%v) leaves the screen", bx1, by1, bx2, by2)
	}
	widest := strings.NewReplacer("%s", "WWWWWWWWWWWWWWWW", "%02d", "59", "%d", "99")
	check := func(key string, p TextProperties) {
		font := fonts["tournament."+key]
		charW := map[string]float32{"f-4x6.def": 5, "f-6x9.def": 7}[font]
		if charW == 0 {
			t.Errorf("tournament.%s: font %q", key, font)
			return
		}
		// A screenpack text's \n starts a new line.
		lines := strings.Split(widest.Replace(p.Text), `\n`)
		w := float32(0)
		for _, l := range lines {
			w = max(w, float32(len(l))*charW)
		}
		x, y := next.Pos[0]+p.Offset[0], next.Pos[1]+p.Offset[1]
		var x1, x2 float32
		switch p.Font[2] {
		case 1:
			x1, x2 = x, x+w
		case -1:
			x1, x2 = x-w, x
		default:
			x1, x2 = x-w/2, x+w/2
		}
		top, bottom := y-7, y+float32(len(lines)-1)*7
		if x1 < bx1 || x2 > bx2 || top < by1 || bottom > by2 {
			t.Errorf("tournament.%s (%v,%v)-(%v,%v) leaves the next set's box (%v,%v)-(%v,%v)", key, x1, top, x2, bottom, bx1, by1, bx2, by2)
		}
	}
	on := tr.Online
	for key, p := range map[string]TextProperties{
		"online.title": on.Title, "online.ready": on.Ready, "online.here": on.Here, "online.waiting": on.Waiting,
		"online.late": on.Late, "online.joining": on.Joining, "online.failed": on.Failed,
	} {
		check(key, p)
	}
	cl := tr.Claim
	for key, p := range map[string]TextProperties{
		"claim.theirs": cl.Theirs, "claim.theirslost": cl.Theirslost, "claim.counts": cl.Counts, "claim.waiting": cl.Waiting,
		"claim.recorded": cl.Recorded, "claim.disputed": cl.Disputed, "claim.saved": cl.Saved, "claim.conflict": cl.Conflict,
	} {
		check(key, p)
	}
	// The status lines sit below the opponent line, and the second line
	// (no-show, countdown) below them.
	if on.Ready.Offset[1] <= next.Opponent.Offset[1] || on.Late.Offset[1] <= on.Ready.Offset[1] ||
		cl.Counts.Offset[1] <= cl.Theirs.Offset[1] {
		t.Errorf("line order: opponent %v ready %v late %v theirs %v counts %v", next.Opponent.Offset[1], on.Ready.Offset[1],
			on.Late.Offset[1], cl.Theirs.Offset[1], cl.Counts.Offset[1])
	}
	// The board's credit line is on screen, right of the title.
	c := tr.Site.Credit
	if c.Offset[0] > 320 || c.Offset[0]-float32(len("BRACKET ON CHALLONGE"))*5 < 160 || c.Offset[1] < 6 || c.Offset[1] >= tr.Board.Live.Header.Offset[1] {
		t.Errorf("site credit at %v", c.Offset)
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
	// Charts: the bracket and pools windows are on screen and end above
	// the info line (where the highlighted set's line is); the 16-player
	// single elimination bracket (4 columns, 8 boxes in the first) fits
	// the bracket window without scrolling, the 8-player one too.
	br, po := tr.Bracket, tr.Pools
	for name, w := range map[string][4]float32{"bracket": br.Area, "pools": po.Area} {
		inside(name+" window", w[0], w[1], w[2], w[3])
		if w[3] >= bottom {
			t.Errorf("the %s window ends at y=%v, the info line starts at %v", name, w[3], bottom)
		}
		if w[1] <= tr.Bracket.Title.Offset[1] {
			t.Errorf("the %s window starts at y=%v, over the title", name, w[1])
		}
	}
	if br.Detail.Offset[1] != tr.Info.Offset[1] {
		t.Errorf("the bracket's detail line is at y=%v, not on the info line (%v)", br.Detail.Offset[1], tr.Info.Offset[1])
	}
	w, h, gx, gy := br.Size[0], br.Size[1], br.Spacing[0], br.Spacing[1]
	innerW, innerH := br.Area[2]-br.Area[0]-br.Margin[0], br.Area[3]-br.Area[1]-br.Margin[1]
	for _, n := range []float32{8, 16} {
		cols := float32(math.Log2(float64(n)))
		// Height: the last first-round box's bottom, (m-0.5)*unit + h/2
		// (as tournament_chart.lua lays it out).
		width, height := cols*(w+gx)-gx, (n/2)*(h+gy)-gy/2
		if width > innerW || height > innerH {
			t.Errorf("a %v-player bracket (%vx%v) does not fit the window's %vx%v", n, width, height, innerW, innerH)
		}
	}
	// The boxes fill the layout's size (review: one size, not two): every
	// style's coords only move the edges, by default not at all.
	for name, el := range map[string]LobbyElementProperties{"set": br.Set, "self": br.Self, "live": br.Live,
		"active": br.Active, "dead": br.Dead, "disputed": br.Disputed} {
		if !el.Box.Visible || el.Box.Coords != [4]int32{} {
			t.Errorf("bracket.%s.box: visible %v coords %v, want a visible box filling the size", name, el.Box.Visible, el.Box.Coords)
		}
	}
	// The scores sit inside the box, right of the names' start.
	for _, sc := range []TextProperties{br.Score1, br.Score2} {
		if sc.Offset[0] <= br.P1.Offset[0] || sc.Offset[0] > w || sc.Offset[1] > h {
			t.Errorf("bracket score at %v, outside the %vx%v box", sc.Offset, w, h)
		}
	}
	if br.P2.Offset[1] > h || br.P1.Offset[1] >= br.P2.Offset[1] {
		t.Errorf("bracket names at %v and %v in a box %v high", br.P1.Offset, br.P2.Offset, h)
	}
	// A 14-row pool fits the pools window; a 6-player pool's cells and
	// totals fit beside the names.
	cw, ch := po.Cell.Size[0], po.Cell.Size[1]
	if rows := (po.Area[3] - po.Area[1] - po.Margin[1]) / ch; rows < 14 {
		t.Errorf("the pools window shows %v rows, want 14", rows)
	}
	if width := po.Namewidth + 6*cw + po.Rank.Offset[0] + 8; width > po.Area[2]-po.Area[0] {
		t.Errorf("a 6-player pool is %v wide", width)
	}
	if !br.Line.Visible || !br.Line.Self.Visible || br.Line.Col == br.Line.Self.Col || br.Linewidth != 1 {
		t.Errorf("bracket lines: %+v, self %+v, width %v", br.Line.Col, br.Line.Self.Col, br.Linewidth)
	}
	if tr.Board.Bracketpages != 3 {
		t.Errorf("board.bracketpages = %v", tr.Board.Bracketpages)
	}
}

// The menus' order and hiding follow the INI, as in [Title Info]: the
// defaults in their order, and an empty itemname hides an item.
func TestTournamentMenuOrder(t *testing.T) {
	defs := collectMenuOrderEntries(defaultMotifINI(t), "Lobby Info", "tournament.menu.itemname.")
	final, _ := menuItemOrder(nil, defs)
	if want := []string{"confirmclaim", "problem", "signup", "leave", "checkin", "sets", "standings", "bracket", "series", "rules", "setup", "board", "organiser", "back"}; !reflect.DeepEqual(final, want) {
		t.Errorf("event menu %v, want %v", final, want)
	}
	odefs := collectMenuOrderEntries(defaultMotifINI(t), "Lobby Info", "tournament.organiser.menu.itemname.")
	ofinal, _ := menuItemOrder(nil, odefs)
	if want := []string{"attention", "calls", "setups", "players", "event", "schedule", "series", "checkin", "autocall", "callnext", "start", "redraw", "board", "site", "delete", "back"}; !reflect.DeepEqual(ofinal, want) {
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
