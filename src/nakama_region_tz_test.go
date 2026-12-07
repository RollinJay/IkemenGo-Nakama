package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	lua "github.com/yuin/gopher-lua"
)

func TestRegionForZone(t *testing.T) {
	for zone, want := range map[string]string{
		"Pacific/Honolulu":               "us-west",
		"America/Los_Angeles":            "us-west",
		"America/Vancouver":              "us-west",
		"America/Tijuana":                "us-west",
		"America/Denver":                 "us-west",
		"America/Phoenix":                "us-west",
		"America/Anchorage":              "us-west",
		"US/Pacific":                     "us-west",
		"America/Chicago":                "us-east",
		"America/New_York":               "us-east",
		"America/Toronto":                "us-east",
		"America/Winnipeg":               "us-east",
		"America/Halifax":                "us-east",
		"America/Indiana/Indianapolis":   "us-east",
		"America/Mexico_City":            "latam",
		"America/Monterrey":              "latam",
		"America/Hermosillo":             "latam",
		"America/Guatemala":              "latam",
		"America/Panama":                 "latam",
		"America/Havana":                 "latam",
		"America/Puerto_Rico":            "latam",
		"America/Santo_Domingo":          "latam",
		"America/Bogota":                 "sa",
		"America/Caracas":                "sa",
		"America/Lima":                   "sa",
		"America/Santiago":               "sa",
		"America/Sao_Paulo":              "sa",
		"America/Argentina/Buenos_Aires": "sa",
		"America/Montevideo":             "sa",
		"Europe/London":                  "eu",
		"Europe/Paris":                   "eu",
		"Europe/Berlin":                  "eu",
		"Europe/Moscow":                  "eu",
		"Europe/Istanbul":                "eu",
		"Asia/Istanbul":                  "eu",
		"Atlantic/Reykjavik":             "eu",
		"Africa/Cairo":                   "af",
		"Africa/Lagos":                   "af",
		"Africa/Johannesburg":            "af",
		"Africa/Nairobi":                 "af",
		"Asia/Riyadh":                    "me",
		"Asia/Dubai":                     "me",
		"Asia/Tehran":                    "me",
		"Asia/Jerusalem":                 "me",
		"Asia/Karachi":                   "sas",
		"Asia/Kolkata":                   "sas",
		"Asia/Calcutta":                  "sas",
		"Asia/Dhaka":                     "sas",
		"Asia/Kathmandu":                 "sas",
		"Asia/Manila":                    "sea",
		"Asia/Singapore":                 "sea",
		"Asia/Jakarta":                   "sea",
		"Asia/Bangkok":                   "sea",
		"Asia/Ho_Chi_Minh":               "sea",
		"Asia/Shanghai":                  "asia",
		"Asia/Hong_Kong":                 "asia",
		"Asia/Taipei":                    "asia",
		"Asia/Tokyo":                     "asia",
		"Asia/Seoul":                     "asia",
		"Australia/Perth":                "oce",
		"Australia/Sydney":               "oce",
		"Pacific/Auckland":               "oce",
		"Pacific/Fiji":                   "oce",
		"UTC":                            "",
		"GMT":                            "",
		"Etc/UTC":                        "",
		"Etc/GMT+3":                      "",
		"Universal":                      "",
		"":                               "",
		"Mars/Olympus_Mons":              "",
		// Russia east of the Urals: Siberia's routes run through Moscow
		// (eu), the Far East's beside Vladivostok (asia); Greenland
		// through Iceland and Denmark, Thule is a US base; Guam and the
		// Northern Marianas by Japan.
		"Asia/Yekaterinburg":   "eu",
		"Asia/Omsk":            "eu",
		"Asia/Novosibirsk":     "eu",
		"Asia/Barnaul":         "eu",
		"Asia/Tomsk":           "eu",
		"Asia/Novokuznetsk":    "eu",
		"Asia/Krasnoyarsk":     "eu",
		"Asia/Magadan":         "asia",
		"Asia/Srednekolymsk":   "asia",
		"Asia/Kamchatka":       "asia",
		"Asia/Anadyr":          "asia",
		"Asia/Ust-Nera":        "asia",
		"America/Nuuk":         "eu",
		"America/Godthab":      "eu",
		"America/Scoresbysund": "eu",
		"America/Danmarkshavn": "eu",
		"America/Thule":        "us-east",
		"Pacific/Guam":         "asia",
		"Pacific/Saipan":       "asia",
	} {
		if got := regionForZone(zone); got != want {
			t.Errorf("regionForZone(%q) = %q, want %q", zone, got, want)
		}
	}
	// Every table value is a region of the table.
	for zone, r := range regionZones {
		if _, ok := hostproto.RegionByID(r); !ok {
			t.Errorf("%s: unknown region %q", zone, r)
		}
	}
	for key, r := range regionWindowsKeys {
		if _, ok := hostproto.RegionByID(r); !ok {
			t.Errorf("%s: unknown region %q", key, r)
		}
	}
}

func TestRegionForOffset(t *testing.T) {
	h := func(x float64) int { return int(x * 3600) }
	for _, c := range []struct {
		hours float64
		want  string
	}{
		{-12, "us-west"}, {-10, "us-west"}, {-8, "us-west"}, {-7, "us-west"},
		{-6, "us-east"}, {-5, "us-east"},
		{-4.5, "sa"}, {-4, "sa"}, {-3.5, "sa"}, {-3, "sa"},
		{-2, "eu"}, {0, "eu"}, {1, "eu"}, {2, "eu"},
		{3, "me"}, {3.5, "me"}, {4, "me"},
		{4.5, "sas"}, {5, "sas"}, {5.5, "sas"}, {5.75, "sas"}, {6, "sas"},
		{6.5, "sea"}, {7, "sea"},
		{8, "asia"}, {9, "asia"},
		{9.5, "oce"}, {10, "oce"}, {12, "oce"}, {13, "oce"}, {14, "oce"},
	} {
		if got := regionForOffset(h(c.hours)); got != c.want {
			t.Errorf("regionForOffset(%+v h) = %q, want %q", c.hours, got, c.want)
		}
	}
	// Standard offsets of zones with daylight saving time, both
	// hemispheres: the smaller of January's and July's.
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		zone string
		std  float64
		want string
	}{
		{"America/Chicago", -6, "us-east"},
		{"America/Denver", -7, "us-west"},
		{"America/Santiago", -4, "sa"},
		{"Europe/London", 0, "eu"},
		{"Europe/Helsinki", 2, "eu"},
		{"Australia/Sydney", 10, "oce"},
		{"Australia/Adelaide", 9.5, "oce"},
		{"Pacific/Auckland", 12, "oce"},
		{"Asia/Kolkata", 5.5, "sas"},
		{"Asia/Tashkent", 5, "sas"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Skipf("no zone data: %v", err)
		}
		if got := standardOffset(loc, now); got != h(c.std) {
			t.Errorf("%s: standard offset %d s, want %d", c.zone, got, h(c.std))
		}
		if got := regionForOffset(standardOffset(loc, now)); got != c.want {
			t.Errorf("%s: %q, want %q", c.zone, got, c.want)
		}
	}
	// A loadable name missing from the tables falls back to its offset.
	if got := regionGuessFor("Asia/Qatar_Test_Missing", false, time.UTC, now); got != "" {
		t.Errorf("unloadable name guessed %q", got)
	}
	if _, err := time.LoadLocation("Indian/Kerguelen"); err == nil {
		if got := regionGuessFor("Indian/Kerguelen", false, time.UTC, now); got != "sas" {
			t.Errorf("Kerguelen by its offset: %q", got)
		}
	}
	// No zone name (TZ unset, no /etc/timezone, /etc/localtime a copied
	// file): time.Local's offset, unless it is UTC all year (a clock set to
	// UTC, or Android's time.Local) and says nothing.
	if got := regionGuessFor("", false, time.FixedZone("x", 9*3600), now); got != "asia" {
		t.Errorf("no name, +9: %q", got)
	}
	if ny, err := time.LoadLocation("America/New_York"); err == nil {
		if got := regionGuessFor("", false, ny, now); got != "us-east" {
			t.Errorf("no name, New York's rules: %q", got)
		}
	}
	if london, err := time.LoadLocation("Europe/London"); err == nil {
		if got := regionGuessFor("", false, london, now); got != "eu" {
			t.Errorf("no name, London's rules: %q", got)
		}
	}
	if got := regionGuessFor("", false, time.UTC, now); got != "" {
		t.Errorf("no name, UTC guessed %q", got)
	}
	if got := regionGuessFor("", false, time.FixedZone("Local", 0), now); got != "" {
		t.Errorf("no name, offset 0 all year guessed %q", got)
	}
	if got := regionGuessFor("Etc/GMT-9", false, time.UTC, now); got != "" {
		t.Errorf("Etc/GMT-9 guessed %q", got)
	}
	if got := regionGuessFor("Nowhere/Atlantis", false, time.UTC, now); got != "" {
		t.Errorf("unknown zone guessed %q", got)
	}
}

func TestRegionForWindowsKey(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for key, want := range map[string]string{
		"Pacific Standard Time":          "us-west",
		"Pacific Standard Time (Mexico)": "us-west",
		"Hawaiian Standard Time":         "us-west",
		"Mountain Standard Time":         "us-west",
		"Central Standard Time":          "us-east",
		"Eastern Standard Time":          "us-east",
		"Central Standard Time (Mexico)": "latam",
		"Central America Standard Time":  "latam",
		"SA Pacific Standard Time":       "sa",
		"E. South America Standard Time": "sa",
		"GMT Standard Time":              "eu",
		"W. Europe Standard Time":        "eu",
		"Turkey Standard Time":           "eu",
		"Egypt Standard Time":            "af",
		"South Africa Standard Time":     "af",
		"Arab Standard Time":             "me",
		"Arabian Standard Time":          "me",
		"Pakistan Standard Time":         "sas",
		"India Standard Time":            "sas",
		"Singapore Standard Time":        "sea",
		"SE Asia Standard Time":          "sea",
		"China Standard Time":            "asia",
		"Tokyo Standard Time":            "asia",
		"AUS Eastern Standard Time":      "oce",
		"New Zealand Standard Time":      "oce",
		"UTC":                            "",
		"UTC-02":                         "",
		"UTC+12":                         "",
		"Mars Standard Time":             "",
		"Ekaterinburg Standard Time":     "eu",
		"N. Central Asia Standard Time":  "eu",
		"North Asia Standard Time":       "eu",
		"Altai Standard Time":            "eu",
		"Tomsk Standard Time":            "eu",
		"Novosibirsk Standard Time":      "eu",
		"Magadan Standard Time":          "asia",
		"Russia Time Zone 10":            "asia",
		"Russia Time Zone 11":            "asia",
		"Sakhalin Standard Time":         "asia",
		"Greenland Standard Time":        "eu",
	} {
		if got := regionForWindowsKey(key); got != want {
			t.Errorf("regionForWindowsKey(%q) = %q, want %q", key, got, want)
		}
	}
	// Singapore's key is Southeast Asia although UTC+8 is East Asia.
	if regionForOffset(8*3600) != "asia" {
		t.Error("UTC+8 is not East Asia")
	}
	// An unknown key uses time.Local's offset (right on Windows); UTC keys
	// and an empty key give nothing; a padded key still maps.
	if got := regionGuessFor("Mars Standard Time", true, time.FixedZone("x", 9*3600), now); got != "asia" {
		t.Errorf("unknown key: %q", got)
	}
	for _, key := range []string{"", "UTC", "UTC-11"} {
		if got := regionGuessFor(key, true, time.FixedZone("x", 9*3600), now); got != "" {
			t.Errorf("%q guessed %q", key, got)
		}
	}
	if got := regionGuessFor(" Tokyo Standard Time ", true, time.UTC, now); got != "asia" {
		t.Errorf("padded key: %q", got)
	}
}

// The Unix reader: TZ (with or without ':' or a path), /etc/timezone
// (a name or a path), the /etc/localtime link.
func TestReadZone(t *testing.T) {
	type fs struct {
		tz       *string
		timezone string
		link     string
	}
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		fs   fs
		want string
	}{
		{fs{tz: str(":Europe/Paris"), timezone: "Asia/Tokyo"}, "Europe/Paris"},
		{fs{tz: str("/usr/share/zoneinfo/Asia/Tokyo")}, "Asia/Tokyo"},
		{fs{tz: str(""), timezone: "Asia/Manila\n"}, "Asia/Manila"},
		{fs{timezone: "/usr/share/zoneinfo/America/Los_Angeles\n", link: "/usr/share/zoneinfo/Europe/Berlin"}, "America/Los_Angeles"},
		{fs{link: "/var/db/timezone/zoneinfo/Europe/Berlin"}, "Europe/Berlin"},
		{fs{link: "/etc/somewhere"}, ""},
		{fs{}, ""},
	} {
		got := readZone(
			func(k string) (string, bool) {
				if k == "TZ" && c.fs.tz != nil {
					return *c.fs.tz, true
				}
				return "", false
			},
			func(p string) ([]byte, error) {
				if p == "/etc/timezone" && c.fs.timezone != "" {
					return []byte(c.fs.timezone), nil
				}
				return nil, os.ErrNotExist
			},
			func(p string) (string, error) {
				if p == "/etc/localtime" && c.fs.link != "" {
					return c.fs.link, nil
				}
				return "", errors.New("not a link")
			})
		if got != c.want {
			t.Errorf("%+v: %q, want %q", c.fs, got, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// The guess in the server directory

func withRegionGuess(t *testing.T, region string) {
	t.Helper()
	old := regionGuessFunc
	regionGuessFunc = func() string { return region }
	t.Cleanup(func() { regionGuessFunc = old })
}

func slHomeRow(id, region, label string) NakamaServerProfile {
	p := slHome()
	p.ID, p.Region, p.RegionLabel = id, region, label
	return p
}

// Without a directory (no list, no pings) the shipped default's server
// is used from the time zone's region row, else the first nearby one
// (hostproto.NearbyByPreference order: the region's own neighbours as
// written, then the regions that list it), else the default row; the same
// at every start.
func TestServerRegionGuessNoDirectory(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	raw := slProfilesJSON(t, nil, slHome(), slHomeRow("home-eu", "eu", "Europe Central"), slHomeRow("home-sea", "sea", ""))
	for guess, want := range map[string]string{
		"":        "home",
		"us-west": "home",
		"eu":      "home-eu",
		"af":      "home-eu",  // af's nearby: eu, me
		"sas":     "home-sea", // sas's nearby: me, sea
		"asia":    "home-sea", // asia's neighbours: sea, oce, us-west
		"oce":     "home-sea", // oce's neighbours: sea, us-west, asia
		"me":      "home-eu",  // me's neighbours: eu, sas, af
		"sa":      "home",     // sa's nearby: latam, us-east: no row
	} {
		withRegionGuess(t, guess)
		g := newSLGame(t, raw, serverNetwork{})
		for range 2 {
			d := g.open(t)
			if p, err := d.chosen(); err != nil || p.ID != want {
				t.Errorf("guess %q: chosen %s (%v), want %s", guess, p.ID, err, want)
			}
			if v := d.view(); v.Selected != want || v.Notice != "" {
				t.Errorf("guess %q: view selected %s notice %q", guess, v.Selected, v.Notice)
			}
		}
		if files := g.saveFiles(t); len(files) != 0 {
			t.Errorf("guess %q: saved %v", guess, files)
		}
	}
}

func writeChoice(t *testing.T, g *slGame, c serverChoice) {
	t.Helper()
	if err := os.MkdirAll(g.save, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.save, "online_server_choice.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// The guess never replaces a manual choice, a signed-in choice once the
// move has run, or a fresh automatic pick.
func TestServerRegionGuessKeepsChoices(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	withRegionGuess(t, "eu")
	yes := true
	for name, c := range map[string]serverChoice{
		"manual":    {V: 1, Mode: serverModeManual, ServerID: "home"},
		"manual-in": {V: 1, Mode: serverModeManual, ServerID: "home", LoggedIn: true},
		"signed-in": {V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "home", LoggedIn: true, RegionGuessed: true},
		"fresh":     {V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "home", PickedAt: slT0.Add(-time.Hour), RegionGuessed: true},
	} {
		g := newRegionPickGame(t, nil)
		writeChoice(t, g.slGame, c)
		d := g.open(t)
		if p, _ := d.chosen(); p.ID != "home" {
			t.Errorf("%s: moved to %s", name, p.ID)
		}
		if v := d.view(); v.Notice != "" {
			t.Errorf("%s: notice %q", name, v.Notice)
		}
		if got := g.savedChoice(t); got.RegionGuessed != c.RegionGuessed || got.ServerID != "home" {
			t.Errorf("%s: saved %+v", name, got)
		}
	}
	// An automatic choice that expired (not signed in) is re-picked; until
	// then the default's guessed row is used.
	g := newRegionPickGame(t, nil)
	writeChoice(t, g.slGame, serverChoice{V: 1, Mode: serverModeAuto, ServerID: "a", PickedAt: slT0.Add(-serverChoiceKeep - time.Hour)})
	d := g.open(t)
	if p, _ := d.chosen(); p.ID != "home-eu" {
		t.Errorf("expired: %s", p.ID)
	}
}

// Once, an automatic choice on a server with region rows moves to the
// time zone's row: signed in or not, LoggedIn and the mode kept, with a
// notice shown once. Manual choices are never moved; a server without
// region rows leaves the move for later.
func TestServerRegionGuessMoveOnce(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	withRegionGuess(t, "eu")
	yes := true
	g := newRegionPickGame(t, nil)
	writeChoice(t, g.slGame, serverChoice{V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "home", LoggedIn: true, PickedAt: slT0.Add(-30 * 24 * time.Hour)})
	d := g.open(t)
	v := d.view()
	if v.Selected != "home-eu" || v.NoticeID != 1 || !v.Sticky {
		t.Fatalf("view %+v", v)
	}
	if v.Notice != "Searching from Europe Central first (your time zone). Change it in the SERVER menu." {
		t.Fatalf("notice %q", v.Notice)
	}
	c := g.savedChoice(t)
	if c.ServerID != "home-eu" || !c.LoggedIn || c.Mode != serverModeAuto || !c.RegionGuessed {
		t.Fatalf("saved %+v", c)
	}
	if v := d.view(); v.NoticeID != 1 {
		t.Fatalf("the notice came again: %d", v.NoticeID)
	}
	d2 := g.open(t)
	if v := d2.view(); v.Selected != "home-eu" || v.Notice != "" || v.NoticeID != 0 {
		t.Fatalf("after a restart: %+v", v)
	}
	// The player's own pick of another row is manual: it stays.
	if err := d2.selectServer("home"); err != nil {
		t.Fatal(err)
	}
	if v := g.open(t).view(); v.Selected != "home" || v.Notice != "" {
		t.Fatalf("after the player's own pick: %+v", v)
	}
	if c := g.savedChoice(t); !c.LoggedIn {
		t.Fatalf("the row switch lost LoggedIn: %+v", c)
	}

	// A manual choice is never moved, and the move stays pending.
	g = newRegionPickGame(t, nil)
	writeChoice(t, g.slGame, serverChoice{V: 1, Mode: serverModeManual, ServerID: "home", LoggedIn: true})
	if v := g.open(t).view(); v.Selected != "home" || v.Notice != "" {
		t.Fatalf("manual: %+v", v)
	}
	if c := g.savedChoice(t); c.RegionGuessed {
		t.Fatalf("manual: %+v", c)
	}

	// No guess: the flag is set, nothing moves.
	withRegionGuess(t, "")
	g = newRegionPickGame(t, nil)
	writeChoice(t, g.slGame, serverChoice{V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "home", LoggedIn: true})
	if v := g.open(t).view(); v.Selected != "home" || v.Notice != "" {
		t.Fatalf("no guess: %+v", v)
	}
	if c := g.savedChoice(t); !c.RegionGuessed || c.ServerID != "home" {
		t.Fatalf("no guess: %+v", c)
	}

	// A server without region rows: no move, no flag.
	withRegionGuess(t, "eu")
	g = newRegionPickGame(t, nil)
	writeChoice(t, g.slGame, serverChoice{V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "a", LoggedIn: true})
	if v := g.open(t).view(); v.Selected != "a" || v.Notice != "" {
		t.Fatalf("no rows: %+v", v)
	}
	if c := g.savedChoice(t); c.RegionGuessed {
		t.Fatalf("no rows: %+v", c)
	}
}

// An automatic pick takes the winning server's guessed row and records
// that the guess was applied (no later move or notice).
func TestServerRegionGuessPick(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	withRegionGuess(t, "eu")
	g := newRegionPickGame(t, nil)
	d := g.open(t)
	d.mu.Lock()
	cands := d.candidatesLocked()
	d.pickLocked(cands, map[string]int{"home": 20, "home-eu": 20, "a": 90, "b": 90})
	c, notice := d.choice, d.notice
	d.mu.Unlock()
	if c.ServerID != "home-eu" || !c.RegionGuessed || notice != "" {
		t.Fatalf("pick %+v notice %q", c, notice)
	}
	// Another server wins: its own row, the flag not set by it.
	d.mu.Lock()
	d.choice = serverChoice{}
	d.pickLocked(cands, map[string]int{"home": 90, "home-eu": 90, "a": 20, "b": 90})
	c = d.choice
	d.mu.Unlock()
	if c.ServerID != "a" || c.RegionGuessed {
		t.Fatalf("pick %+v", c)
	}
	if !strings.Contains(regionLabelOf("eu", ""), "Europe") {
		t.Fatal("eu label")
	}
}

// With no row of the guessed region, the automatic choice falls back in
// that region's own neighbour order: East Asia goes to Southeast Asia
// before NA West, even though NA West comes first in the table.
func TestServerRegionGuessFallbackOrder(t *testing.T) {
	row := func(id, region string) serverCandidate {
		return serverCandidate{Profile: NakamaServerProfile{ID: id, Host: "one.ikemen.test", Port: 7350, Region: region}, Source: serverSourceShipped}
	}
	cands := []serverCandidate{row("home", "us-west"), row("home-eu", "eu"), row("home-sea", "sea"), row("home-oce", "oce")}
	for guess, want := range map[string]string{"asia": "home-sea", "sas": "home-sea", "me": "home-eu", "latam": "home", "sea": "home-sea"} {
		g := guess
		d := &serverDirectory{regionGuess: func() string { return g }}
		if got := d.preferRegionLocked(cands, cands[0]).Profile.ID; got != want {
			t.Errorf("guess %s: picked %s, want %s", guess, got, want)
		}
	}
}

// nakama.localOffset(epoch) is time.Local's offset at epoch, daylight
// saving included; with time.Local UTC (Android) it is the device's named
// zone's, and 0 when that name does not load. time.Local is never changed
// by it, and the test puts it back.
func TestNakamaLocalOffset(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Skip(err)
	}
	prevLocal, prevZone := time.Local, localOffsetZone
	defer func() { time.Local, localOffsetZone = prevLocal, prevZone }()
	prev := sys.nakama
	sys.nakama = nil
	defer func() { sys.nakama = prev }()
	l := lua.NewState()
	defer l.Close()
	defer rankedClaims.setListener(nil)
	nakamaScriptInit(l)
	call := func(arg string) int {
		t.Helper()
		if err := l.DoString("result = nakama.localOffset(" + arg + ")"); err != nil {
			t.Fatal(err)
		}
		n, ok := l.GetGlobal("result").(lua.LNumber)
		if !ok {
			t.Fatalf("localOffset(%s) = %v", arg, l.GetGlobal("result"))
		}
		return int(n)
	}
	// 2026-01-15 12:00 UTC (standard time) and 2026-07-15 12:00 UTC
	// (daylight saving time); the US changes on 2026-03-08 at 07:00 UTC.
	const jan, jul, before, after = 1768478400, 1784116800, 1772953200 - 60, 1772953200 + 60
	time.Local = ny
	localOffsetZone = func() *time.Location {
		t.Error("the zone name was read while time.Local is not UTC")
		return nil
	}
	for arg, want := range map[string]int{
		"1768478400": -18000, "1784116800": -14400, "1772953140": -18000, "1772953260": -14400, "1768478400.9": -18000,
	} {
		if got := call(arg); got != want {
			t.Errorf("New York localOffset(%s) = %d, want %d", arg, got, want)
		}
	}
	if got, want := localOffsetAt(before, ny, nil), -18000; got != want {
		t.Errorf("before the change %d, want %d", got, want)
	}
	if got, want := localOffsetAt(after, ny, nil), -14400; got != want {
		t.Errorf("after the change %d, want %d", got, want)
	}
	if got := call(""); got != -18000 && got != -14400 {
		t.Errorf("localOffset() = %d, want New York's offset now", got)
	}
	localOffsetZone = prevZone

	// time.Local UTC (Android): the named zone's offset.
	time.Local = time.UTC
	localOffsetZone = func() *time.Location { return loadLocalZone(" Asia/Tokyo ", false) }
	if got := call("1768478400"); got != 32400 {
		t.Errorf("UTC with a Tokyo zone name: %d, want 32400", got)
	}
	localOffsetZone = func() *time.Location { return loadLocalZone("America/New_York", false) }
	if got, want := call("1784116800"), -14400; got != want {
		t.Errorf("UTC with a New York zone name in July: %d, want %d", got, want)
	}
	// A name that does not load, a Windows key and no name give 0.
	for _, z := range []struct {
		name    string
		windows bool
	}{{"Not/AZone", false}, {"Pacific Standard Time", true}, {"", false}} {
		z := z
		localOffsetZone = func() *time.Location { return loadLocalZone(z.name, z.windows) }
		if got := call("1784116800"); got != 0 {
			t.Errorf("UTC with zone %q (windows %v): %d, want 0", z.name, z.windows, got)
		}
	}
	// A zone that is UTC all year (Iceland) counts as UTC, so the named
	// zone decides; nil local too.
	if reykjavik, err := time.LoadLocation("Atlantic/Reykjavik"); err == nil {
		if got := localOffsetAt(jul, reykjavik, func() *time.Location { return tokyo }); got != 32400 {
			t.Errorf("Reykjavik with a Tokyo name: %d", got)
		}
	}
	if got := localOffsetAt(jan, nil, nil); got != 0 {
		t.Errorf("nil local, nil zone: %d", got)
	}
	if time.Local != time.UTC {
		t.Error("localOffset changed time.Local")
	}
}
