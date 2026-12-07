package main

// The first-start region guess: the player's time zone gives the region
// row of their server to search from first (nakama_serverlist.go's
// preferRegionLocked). A guess only picks among the region rows of one
// server (one host and port, the same account); it never picks a server.
//
// The zone name comes from a per-platform reader (localZone):
// nakama_region_tz_unix.go (Linux, macOS, iOS: TZ, /etc/timezone, the
// /etc/localtime link), nakama_region_tz_android.go (the
// persist.sys.timezone property; time.Local is UTC there) and
// nakama_region_tz_windows.go (the registry's TimeZoneKeyName, a Windows
// key such as "Pacific Standard Time", never localized).
//
// An IANA name maps by regionForZone, else by its standard UTC offset
// (regionForOffset). A Windows key maps by regionForWindowsKey, else by
// time.Local's standard offset (right on Windows). No IANA name at all
// maps by time.Local's standard offset too, unless time.Local is UTC all
// year. UTC, GMT and Etc/* give no guess: a device whose clock is set to
// UTC must not move anyone.

import (
	"log"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// regionZones maps whole IANA names (and the common old aliases) to a
// region id. regionForZone tries it first, then regionZonePrefixes.
var regionZones = map[string]string{}

func init() {
	add := func(region string, names ...string) {
		for _, n := range names {
			regionZones[n] = region
		}
	}
	// Pacific and Mountain time, Alaska and Hawaii.
	add("us-west",
		"America/Los_Angeles", "America/Vancouver", "America/Tijuana", "America/Ensenada", "America/Santa_Isabel",
		"America/Whitehorse", "America/Dawson", "America/Dawson_Creek", "America/Fort_Nelson", "America/Creston",
		"America/Denver", "America/Boise", "America/Phoenix", "America/Edmonton", "America/Yellowknife",
		"America/Cambridge_Bay", "America/Inuvik", "America/Shiprock",
		"America/Anchorage", "America/Juneau", "America/Sitka", "America/Metlakatla", "America/Nome",
		"America/Yakutat", "America/Adak", "America/Atka",
		"Pacific/Honolulu", "Pacific/Johnston",
		"US/Pacific", "US/Mountain", "US/Arizona", "US/Alaska", "US/Aleutian", "US/Hawaii",
		"Canada/Pacific", "Canada/Mountain", "Canada/Yukon", "Navajo",
		"PST8PDT", "MST7MDT", "MST", "HST")
	// Central and Eastern time, Atlantic Canada.
	add("us-east",
		"America/Chicago", "America/New_York", "America/Detroit", "America/Toronto", "America/Montreal",
		"America/Winnipeg", "America/Regina", "America/Swift_Current", "America/Rainy_River", "America/Rankin_Inlet",
		"America/Resolute", "America/Atikokan", "America/Coral_Harbour", "America/Iqaluit", "America/Pangnirtung",
		"America/Nipigon", "America/Thunder_Bay", "America/Menominee", "America/Indianapolis", "America/Louisville",
		"America/Fort_Wayne", "America/Knox_IN",
		"America/Halifax", "America/Glace_Bay", "America/Moncton", "America/Goose_Bay", "America/St_Johns",
		"America/Miquelon", "Atlantic/Bermuda", "America/Thule",
		"US/Central", "US/Eastern", "US/East-Indiana", "US/Indiana-Starke", "US/Michigan",
		"Canada/Central", "Canada/Eastern", "Canada/Saskatchewan", "Canada/Atlantic", "Canada/Newfoundland",
		"CST6CDT", "EST5EDT", "EST")
	// Mexico, Central America and the Caribbean.
	add("latam",
		"America/Mexico_City", "America/Monterrey", "America/Merida", "America/Cancun", "America/Matamoros",
		"America/Chihuahua", "America/Ojinaga", "America/Ciudad_Juarez", "America/Hermosillo", "America/Mazatlan",
		"America/Bahia_Banderas",
		"America/Guatemala", "America/Belize", "America/El_Salvador", "America/Tegucigalpa", "America/Managua",
		"America/Costa_Rica", "America/Panama",
		"America/Havana", "America/Jamaica", "America/Port-au-Prince", "America/Santo_Domingo", "America/Puerto_Rico",
		"America/Nassau", "America/Cayman", "America/Grand_Turk", "America/Barbados", "America/Martinique",
		"America/Guadeloupe", "America/Port_of_Spain", "America/Curacao", "America/Aruba", "America/Kralendijk",
		"America/Lower_Princes", "America/St_Thomas", "America/Tortola", "America/Antigua", "America/Anguilla",
		"America/Dominica", "America/Grenada", "America/St_Lucia", "America/St_Vincent", "America/St_Kitts",
		"America/Montserrat", "America/Marigot", "America/St_Barthelemy",
		"Mexico/General", "Mexico/BajaSur", "Cuba", "Jamaica")
	// South America.
	add("sa",
		"America/Bogota", "America/Caracas", "America/Lima", "America/Guayaquil", "America/La_Paz",
		"America/Santiago", "America/Punta_Arenas", "America/Buenos_Aires", "America/Cordoba", "America/Montevideo",
		"America/Asuncion", "America/Sao_Paulo", "America/Rio_Branco", "America/Manaus", "America/Belem",
		"America/Fortaleza", "America/Recife", "America/Maceio", "America/Bahia", "America/Cuiaba",
		"America/Campo_Grande", "America/Porto_Velho", "America/Boa_Vista", "America/Santarem", "America/Araguaina",
		"America/Noronha", "America/Eirunepe", "America/Cayenne", "America/Paramaribo", "America/Guyana",
		"Atlantic/Stanley", "Atlantic/South_Georgia", "Pacific/Easter", "Pacific/Galapagos",
		"Chile/Continental", "Chile/EasterIsland")
	// Europe outside Europe/* (Europe/* is a prefix), Russia from the Urals
	// to Krasnoyarsk (its routes run through Moscow) and Greenland (through
	// Iceland and Denmark).
	add("eu",
		"Asia/Yekaterinburg", "Asia/Omsk", "Asia/Novosibirsk", "Asia/Barnaul", "Asia/Tomsk", "Asia/Novokuznetsk",
		"Asia/Krasnoyarsk", "America/Nuuk", "America/Godthab", "America/Scoresbysund", "America/Danmarkshavn",
		"Atlantic/Azores", "Atlantic/Madeira", "Atlantic/Canary", "Atlantic/Faroe", "Atlantic/Faeroe",
		"Atlantic/Reykjavik", "Asia/Istanbul", "Turkey", "Iceland", "Portugal", "Poland", "Eire", "GB", "GB-Eire",
		"WET", "CET", "MET", "EET")
	// Africa outside Africa/* (Africa/* is a prefix).
	add("af", "Egypt", "Libya", "Atlantic/Cape_Verde", "Atlantic/St_Helena",
		"Indian/Mauritius", "Indian/Reunion", "Indian/Mahe", "Indian/Comoro", "Indian/Antananarivo", "Indian/Mayotte")
	// The Gulf, Iran, the Levant and the Caucasus.
	add("me",
		"Asia/Dubai", "Asia/Riyadh", "Asia/Qatar", "Asia/Bahrain", "Asia/Kuwait", "Asia/Muscat", "Asia/Baghdad",
		"Asia/Tehran", "Asia/Jerusalem", "Asia/Tel_Aviv", "Asia/Beirut", "Asia/Damascus", "Asia/Amman", "Asia/Gaza",
		"Asia/Hebron", "Asia/Aden", "Asia/Nicosia", "Asia/Famagusta", "Asia/Baku", "Asia/Tbilisi", "Asia/Yerevan",
		"Europe/Nicosia", "Iran", "Israel")
	// South and Central Asia.
	add("sas",
		"Asia/Karachi", "Asia/Kolkata", "Asia/Calcutta", "Asia/Dhaka", "Asia/Dacca", "Asia/Kathmandu",
		"Asia/Katmandu", "Asia/Colombo", "Asia/Thimphu", "Asia/Thimbu", "Asia/Kabul", "Asia/Tashkent",
		"Asia/Samarkand", "Asia/Dushanbe", "Asia/Bishkek", "Asia/Almaty", "Asia/Qostanay", "Asia/Qyzylorda",
		"Asia/Aqtobe", "Asia/Aqtau", "Asia/Atyrau", "Asia/Oral", "Asia/Ashgabat", "Asia/Ashkhabad",
		"Indian/Maldives", "Indian/Chagos")
	// Southeast Asia.
	add("sea",
		"Asia/Manila", "Asia/Singapore", "Asia/Jakarta", "Asia/Pontianak", "Asia/Makassar", "Asia/Ujung_Pandang",
		"Asia/Jayapura", "Asia/Bangkok", "Asia/Kuala_Lumpur", "Asia/Kuching", "Asia/Ho_Chi_Minh", "Asia/Saigon",
		"Asia/Phnom_Penh", "Asia/Vientiane", "Asia/Yangon", "Asia/Rangoon", "Asia/Brunei", "Asia/Dili",
		"Indian/Christmas", "Indian/Cocos", "Singapore")
	// East Asia.
	add("asia",
		"Asia/Shanghai", "Asia/Chongqing", "Asia/Chungking", "Asia/Harbin", "Asia/Urumqi", "Asia/Kashgar",
		"Asia/Hong_Kong", "Asia/Macau", "Asia/Macao", "Asia/Taipei", "Asia/Tokyo", "Asia/Seoul", "Asia/Pyongyang",
		"Asia/Ulaanbaatar", "Asia/Ulan_Bator", "Asia/Hovd", "Asia/Choibalsan", "Asia/Vladivostok", "Asia/Sakhalin",
		"Asia/Yakutsk", "Asia/Khandyga", "Asia/Chita", "Asia/Irkutsk",
		"Asia/Magadan", "Asia/Srednekolymsk", "Asia/Kamchatka", "Asia/Anadyr", "Asia/Ust-Nera",
		"Pacific/Guam", "Pacific/Saipan",
		"PRC", "ROC", "ROK", "Japan", "Hongkong")
	add("oce", "NZ", "NZ-CHAT")
}

// regionZonePrefixes maps whole areas; an America/* or Asia/* name not
// in regionZones falls back to its offset.
var regionZonePrefixes = []struct{ prefix, region string }{
	{"Europe/", "eu"},
	{"Africa/", "af"},
	{"Australia/", "oce"},
	{"Pacific/", "oce"},
	{"Brazil/", "sa"},
	{"Canada/", "us-east"},
	{"America/Indiana/", "us-east"},
	{"America/Kentucky/", "us-east"},
	{"America/North_Dakota/", "us-east"},
	{"America/Argentina/", "sa"},
}

// regionNoGuess tells whether a zone name says nothing about where the
// player is: UTC and its aliases, Etc/*, and empty names.
func regionNoGuess(name string) bool {
	switch name {
	case "", "UTC", "UCT", "GMT", "GMT0", "GMT+0", "GMT-0", "Greenwich", "Universal", "Zulu", "Factory", "localtime":
		return true
	}
	return strings.HasPrefix(name, "Etc/")
}

// regionWindowsNoGuess tells whether a Windows key says nothing about
// where the player is: "UTC" and the bare offset keys ("UTC-02",
// "UTC+12").
func regionWindowsNoGuess(key string) bool {
	return key == "" || strings.HasPrefix(key, "UTC")
}

// regionForZone is the region of an IANA zone name, "" when the name is
// not in the tables (or gives no guess).
func regionForZone(name string) string {
	if regionNoGuess(name) {
		return ""
	}
	if r, ok := regionZones[name]; ok {
		return r
	}
	for _, p := range regionZonePrefixes {
		if strings.HasPrefix(name, p.prefix) {
			return p.region
		}
	}
	return ""
}

// regionForOffset is the region of a standard UTC offset in seconds east
// of UTC (the offset outside daylight saving time).
func regionForOffset(std int) string {
	switch m := std / 60; {
	case m <= -390: // -12 .. -7
		return "us-west"
	case m <= -300: // -6 .. -5
		return "us-east"
	case m <= -180: // -4.5 .. -3
		return "sa"
	case m <= 150: // -2 .. +2
		return "eu"
	case m <= 240: // +3 .. +4
		return "me"
	case m <= 360: // +4.5 .. +6
		return "sas"
	case m <= 420: // +6.5 .. +7
		return "sea"
	case m <= 540: // +8 .. +9
		return "asia"
	default: // +9.5 and more
		return "oce"
	}
}

// standardOffset is loc's offset outside daylight saving time in now's
// year: the smaller of its January and July offsets.
func standardOffset(loc *time.Location, now time.Time) int {
	jan, jul := zoneOffsets(loc, now)
	return min(jan, jul)
}

// zoneOffsets are loc's January and July offsets in now's year.
func zoneOffsets(loc *time.Location, now time.Time) (jan, jul int) {
	y := now.In(loc).Year()
	_, jan = time.Date(y, time.January, 1, 12, 0, 0, 0, loc).Zone()
	_, jul = time.Date(y, time.July, 1, 12, 0, 0, 0, loc).Zone()
	return jan, jul
}

// regionWindowsKeys maps Windows time zone keys (the registry's
// TimeZoneKeyName) to a region id.
var regionWindowsKeys = map[string]string{
	"Hawaiian Standard Time": "us-west", "Aleutian Standard Time": "us-west", "Alaskan Standard Time": "us-west",
	"Pacific Standard Time": "us-west", "Pacific Standard Time (Mexico)": "us-west",
	"US Mountain Standard Time": "us-west", "Mountain Standard Time": "us-west", "Yukon Standard Time": "us-west",

	"Central Standard Time": "us-east", "Canada Central Standard Time": "us-east", "Eastern Standard Time": "us-east",
	"US Eastern Standard Time": "us-east", "Atlantic Standard Time": "us-east", "Newfoundland Standard Time": "us-east",
	"Saint Pierre Standard Time": "us-east",

	"Mountain Standard Time (Mexico)": "latam", "Central Standard Time (Mexico)": "latam",
	"Eastern Standard Time (Mexico)": "latam", "Central America Standard Time": "latam", "Cuba Standard Time": "latam",
	"Haiti Standard Time": "latam", "Turks And Caicos Standard Time": "latam",

	"SA Pacific Standard Time": "sa", "Venezuela Standard Time": "sa", "Paraguay Standard Time": "sa",
	"Central Brazilian Standard Time": "sa", "SA Western Standard Time": "sa", "Pacific SA Standard Time": "sa",
	"E. South America Standard Time": "sa", "SA Eastern Standard Time": "sa", "Argentina Standard Time": "sa",
	"Montevideo Standard Time": "sa", "Magallanes Standard Time": "sa", "Bahia Standard Time": "sa",
	"Tocantins Standard Time": "sa", "Easter Island Standard Time": "sa",

	"Ekaterinburg Standard Time": "eu", "N. Central Asia Standard Time": "eu", "Novosibirsk Standard Time": "eu",
	"Altai Standard Time": "eu", "Tomsk Standard Time": "eu", "North Asia Standard Time": "eu",
	"Greenland Standard Time": "eu",
	"Magadan Standard Time":   "asia", "Russia Time Zone 10": "asia", "Russia Time Zone 11": "asia",
	"Sakhalin Standard Time": "asia",

	"GMT Standard Time": "eu", "Greenwich Standard Time": "eu", "W. Europe Standard Time": "eu",
	"Central Europe Standard Time": "eu", "Romance Standard Time": "eu", "Central European Standard Time": "eu",
	"GTB Standard Time": "eu", "E. Europe Standard Time": "eu", "FLE Standard Time": "eu",
	"Kaliningrad Standard Time": "eu", "Russian Standard Time": "eu", "Turkey Standard Time": "eu",
	"Belarus Standard Time": "eu", "Azores Standard Time": "eu", "Volgograd Standard Time": "eu",
	"Astrakhan Standard Time": "eu", "Saratov Standard Time": "eu", "Russia Time Zone 3": "eu",

	"Morocco Standard Time": "af", "W. Central Africa Standard Time": "af", "South Africa Standard Time": "af",
	"E. Africa Standard Time": "af", "Egypt Standard Time": "af", "Libya Standard Time": "af",
	"Namibia Standard Time": "af", "Sudan Standard Time": "af", "South Sudan Standard Time": "af",
	"Sao Tome Standard Time": "af", "Mauritius Standard Time": "af", "Cape Verde Standard Time": "af",

	"Arabic Standard Time": "me", "Arab Standard Time": "me", "Arabian Standard Time": "me", "Iran Standard Time": "me",
	"Israel Standard Time": "me", "Jordan Standard Time": "me", "Middle East Standard Time": "me",
	"Syria Standard Time": "me", "West Bank Standard Time": "me", "Azerbaijan Standard Time": "me",
	"Georgian Standard Time": "me", "Caucasus Standard Time": "me",

	"Pakistan Standard Time": "sas", "India Standard Time": "sas", "Sri Lanka Standard Time": "sas",
	"Nepal Standard Time": "sas", "Bangladesh Standard Time": "sas", "Afghanistan Standard Time": "sas",
	"West Asia Standard Time": "sas", "Central Asia Standard Time": "sas", "Qyzylorda Standard Time": "sas",

	"SE Asia Standard Time": "sea", "Myanmar Standard Time": "sea", "Singapore Standard Time": "sea",

	"China Standard Time": "asia", "Taipei Standard Time": "asia", "Tokyo Standard Time": "asia",
	"Korea Standard Time": "asia", "North Korea Standard Time": "asia", "Ulaanbaatar Standard Time": "asia",
	"Yakutsk Standard Time": "asia", "Vladivostok Standard Time": "asia", "North Asia East Standard Time": "asia",

	"W. Australia Standard Time": "oce", "Aus Central W. Standard Time": "oce", "AUS Central Standard Time": "oce",
	"Cen. Australia Standard Time": "oce", "E. Australia Standard Time": "oce", "AUS Eastern Standard Time": "oce",
	"Tasmania Standard Time": "oce", "Lord Howe Standard Time": "oce", "West Pacific Standard Time": "oce",
	"New Zealand Standard Time": "oce", "Chatham Islands Standard Time": "oce", "Fiji Standard Time": "oce",
	"Tonga Standard Time": "oce", "Samoa Standard Time": "oce", "Norfolk Standard Time": "oce",
	"Central Pacific Standard Time": "oce", "Bougainville Standard Time": "oce", "Line Islands Standard Time": "oce",
	"Marquesas Standard Time": "oce",
}

// regionForWindowsKey is the region of a Windows time zone key, "" when
// it is not in the table (or is UTC or a bare "UTC+hh" key).
func regionForWindowsKey(key string) string {
	if regionWindowsNoGuess(key) {
		return ""
	}
	return regionWindowsKeys[key]
}

// zoneFromPath is the IANA name in a zone file path (the part after
// "zoneinfo/"), or name itself when it is not such a path.
func zoneFromPath(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, "zoneinfo/"); i >= 0 {
		return name[i+len("zoneinfo/"):]
	}
	return name
}

// readZone is the Unix zone name: TZ (without a leading ':'), then
// /etc/timezone, then the /etc/localtime link's target, each as an IANA
// name. "" when none gives one.
func readZone(env func(string) (string, bool), readFile func(string) ([]byte, error), readlink func(string) (string, error)) string {
	if tz, ok := env("TZ"); ok {
		if tz = zoneFromPath(strings.TrimPrefix(tz, ":")); tz != "" {
			return tz
		}
	}
	if b, err := readFile("/etc/timezone"); err == nil {
		if s := zoneFromPath(string(b)); s != "" {
			return s
		}
	}
	if target, err := readlink("/etc/localtime"); err == nil && strings.Contains(target, "zoneinfo/") {
		return zoneFromPath(target)
	}
	return ""
}

// regionGuessFor is the region of a zone: zone is a Windows key when
// windows, else an IANA name. local is the zone time.Local is in, used for
// an unknown Windows key and for no IANA name at all (TZ unset, no
// /etc/timezone, /etc/localtime a copied file rather than a link) unless
// it is UTC all year, now the clock.
func regionGuessFor(zone string, windows bool, local *time.Location, now time.Time) string {
	zone = strings.TrimSpace(zone)
	if windows {
		if regionWindowsNoGuess(zone) {
			return ""
		}
		if r := regionForWindowsKey(zone); r != "" {
			return r
		}
		return regionForOffset(standardOffset(local, now))
	}
	if zone == "" {
		if jan, jul := zoneOffsets(local, now); jan == 0 && jul == 0 {
			return "" // a clock set to UTC (and Android's time.Local)
		}
		return regionForOffset(standardOffset(local, now))
	}
	if regionNoGuess(zone) {
		return ""
	}
	if r := regionForZone(zone); r != "" {
		return r
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return ""
	}
	return regionForOffset(standardOffset(loc, now))
}

var (
	regionGuessOnce  sync.Once
	regionGuessValue string
)

// localRegionGuess is this device's region guess, read once: a region id
// of hostproto.Regions, or "".
func localRegionGuess() string {
	regionGuessOnce.Do(func() {
		zone, windows := localZone()
		regionGuessValue = regionGuessFor(zone, windows, time.Local, time.Now())
		if _, ok := hostproto.RegionByID(regionGuessValue); !ok {
			regionGuessValue = ""
		}
		if regionGuessValue != "" {
			log.Printf("Server list: time zone %q, region %s first", zone, regionGuessValue)
		}
	})
	return regionGuessValue
}

// regionGuessFunc is the guess new server directories use (tests replace
// it).
var regionGuessFunc = localRegionGuess

// The device zone's UTC offset for the tournament screens'
// nakama.localOffset(epoch): tournament.lua shows a start time the
// server sends as epoch seconds UTC in the player's own zone, and turns a
// picked day and hour back into epoch seconds, with os.date("!*t") and
// this offset, never the device clock or Lua's own zone handling.
//
// It is time.Local's offset, except where time.Local is UTC all year
// while the device names another zone: Android, where time.Local is UTC
// and the zone is the persist.sys.timezone property. There localZone's
// name, when time.LoadLocation can load it, gives the offset. A Windows
// key never loads, and time.Local is right on Windows anyway. Nothing
// here changes time.Local, so regionGuessFor and replay.lua's os.date
// are unaffected.

// localOffsetZone is the zone localOffsetAt falls back to when time.Local
// is UTC all year: localZone's name, loaded once; nil when the device has
// none or it does not load. Tests replace it.
var localOffsetZone = sync.OnceValue(func() *time.Location {
	return loadLocalZone(localZone())
})

// loadLocalZone is the location of a localZone name, nil for a Windows
// key, an empty name or one time.LoadLocation cannot load.
func loadLocalZone(name string, windows bool) *time.Location {
	name = strings.TrimSpace(name)
	if windows || name == "" {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// localOffsetAt is the UTC offset in seconds at epoch (Unix seconds) of
// local, or of zone() when local is UTC all year (nil local counts as
// UTC); 0 when zone() is nil too.
func localOffsetAt(epoch int64, local *time.Location, zone func() *time.Location) int {
	at := time.Unix(epoch, 0)
	if local != nil {
		if jan, jul := zoneOffsets(local, at); jan != 0 || jul != 0 {
			_, off := at.In(local).Zone()
			return off
		}
	}
	if zone != nil {
		if loc := zone(); loc != nil {
			_, off := at.In(loc).Zone()
			return off
		}
	}
	return 0
}
