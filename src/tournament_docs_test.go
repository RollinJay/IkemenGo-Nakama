package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every tournament.* element of the default screenpack is described in
// lobby-screenpack.md, and the READMEs describe the screens.
func TestTournamentScreensDocumented(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	doc := read("../nakama/lobby-screenpack.md")
	// An element's name: its key up to its first property (offset, font,
	// text and the like), or up to and including a group (itemname, panel,
	// valuename, arrow and the like).
	props := map[string]bool{"offset": true, "font": true, "scale": true, "text": true, "box": true, "spr": true,
		"anim": true, "layerno": true, "key": true, "pos": true, "spacing": true, "visibleitems": true, "col": true,
		"alpha": true, "coords": true, "visible": true, "pulse": true, "snd": true, "window": true, "height": true,
		"uppercase": true, "localcoord": true, "facing": true, "palfx": true, "xshear": true, "angle": true}
	groups := map[string]bool{"itemname": true, "panel": true, "valuename": true, "overlay": true, "arrow": true,
		"item": true, "active": true, "bg": true, "boxcursor": true, "boxbg": true, "pagetime": true}
	re := regexp.MustCompile(`^\s*(tournament\.[A-Za-z0-9_.]+)\s*=`)
	seen := map[string]bool{}
	for _, line := range strings.Split(read("resources/defaultMotif.ini"), "\n") {
		m := re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		parts := strings.Split(m[1], ".")
		out := []string{parts[0]}
		for _, p := range parts[1:] {
			if groups[p] {
				out = append(out, p)
				break
			}
			if props[p] {
				break
			}
			out = append(out, p)
		}
		name := strings.Join(out, ".")
		if seen[name] {
			continue
		}
		seen[name] = true
		if !strings.Contains(doc, "`"+name) {
			t.Errorf("lobby-screenpack.md does not describe %s", name)
		}
	}
	if len(seen) < 100 {
		t.Fatalf("only %d tournament elements in the default screenpack", len(seen))
	}
	for _, want := range []string{"onlinetournaments", "tournament.pollSeconds", "tournament.prefsPath", "tournament.pendingPath",
		"tournament.f_setupMatch", "status.text.tournamentsend", "textinput.text.setupname", "textinput.text.setupjoin", "message.tournamentoff",
		// Phase 3: the online screens, live scores, side rules on setups.
		"#### Online sets (phase 3)", "online = 3", "tournament.onlineWaitSeconds", "tournament.onlineResultFrames",
		"tournament.f_setupOnlineSet", "The online call panel", "The claim panel", "REPORT A PROBLEM", "live score", "SWITCH SIDES",
		"WINNER KEEPS", "RESET SESSION", "CONFIRM CLAIM", "PLAY (VENUE",
		// Phase 4: start times, series and the running rule.
		"#### Start times and series (phase 4)", "nakama.localOffset(epoch)", "status.text.tournamentseries",
		"textinput.text.seriesname", "message.tournamentrunning", "message.tournamenthostrunning",
		"tournament.event.status.text.due", "README.md#tournaments-phase-4-schedules-and-series",
		"series = 10", "tournament.pollSeconds.series", "ORGANISER row", "tournament.ask.text.deleteseries"} {
		if !strings.Contains(doc, want) {
			t.Errorf("lobby-screenpack.md does not mention %s", want)
		}
	}
	for path, wants := range map[string][]string{
		"../README.md": {"onlinetournaments", "USE AS SETUP", "lobby-screenpack.md#tournaments", "played online",
			"live score", "README.md#tournaments-phase-3-online-sets"},
		"../nakama/README.md": {"nakama.rpc(", "applyLocalMatchRules(", "### The game's tournament screens", "USE AS SETUP", "save/tournament_pending.json",
			"nakama.beginSet(", "nakama.tournamentClaims()", "nakama.resumeTournamentClaims()", `"tournament_result"`,
			"save/tournament_claims.json", "local = true", "**Online sets** (phase 3)", "ready {score}", "nakama.localOffset(",
			"`series_get` polled with `since`", "`series_delete`"},
	} {
		text := read(path)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not mention %s", path, want)
			}
		}
	}
}
