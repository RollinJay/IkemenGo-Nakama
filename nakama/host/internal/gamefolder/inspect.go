// Package gamefolder works on a game folder (spec §1.1 steps 3, 10 and 11, §2.4.5): it
// inspects it, writes the game's servers.json with the signed directory and the local
// profile, adds the online menu items to the screenpack, installs or updates the fork's engine
// files, and packages the zips players download, refusing anything that would ship a secret.
package gamefolder

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// OnlineItems are the online menu items the screenpack check looks for (§1.1 step 10(f)),
// in the order AddOnlineMenuItems inserts them.
var OnlineItems = []string{"onlinematch", "onlineranked", "onlinelobby", "onlinerankings", "onlinetournaments", "onlineserver"}

// itemText is the default display text of each online item (the engine's defaultMotif.ini).
var itemText = map[string]string{
	"onlinematch":       "QUICK MATCH (ONLINE)",
	"onlineranked":      "RANKED MATCH (ONLINE)",
	"onlinelobby":       "ONLINE LOBBIES",
	"onlinerankings":    "RANKINGS",
	"onlinetournaments": "TOURNAMENTS",
	"onlineserver":      "ONLINE SERVER",
}

// Engine binaries a game folder may hold, by platform.
var engineBinaries = []struct{ name, platform string }{
	{"Ikemen_GO.exe", "windows"},
	{"Ikemen_GO_Linux", "linux"},
	{"I.K.E.M.E.N-Go.app", "macos"},
	{"Ikemen_GO.command", "macos"},
	{"Ikemen_GO_MacOS", "macos"},
	{"Ikemen_GO_MacOSARM", "macos"},
}

// Report is what Inspect found in a game folder.
type Report struct {
	Dir            string
	EngineBinaries []string        // engine programs found at the top level
	ForkEngine     bool            // external/script/online.lua contains nakama.connect
	Motif          string          // the screenpack's system.def, relative to Dir ("/" separators)
	MotifRead      bool            // Motif exists and was read (MenuItems is empty otherwise)
	MenuItems      map[string]bool // onlinematch, onlineranked, onlinelobby, onlinerankings, onlinetournaments, onlineserver
	HasMenuNetwork bool            // the title menu has a menunetwork submenu
	ServersJSON    *hostproto.ClientProfilesFile
	Problems       []string
}

// Inspect reports on the game folder dir (§1.1 step 3 Option A). Problems are things the user
// should fix; an error means dir could not be read at all.
func Inspect(dir string) (Report, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Report{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return Report{}, fmt.Errorf("gamefolder: %w", err)
	}
	if !fi.IsDir() {
		return Report{}, fmt.Errorf("gamefolder: %s is not a folder", abs)
	}
	r := Report{Dir: abs, MenuItems: map[string]bool{}, EngineBinaries: []string{}}
	for _, b := range engineBinaries {
		if _, err := os.Stat(filepath.Join(abs, b.name)); err == nil {
			r.EngineBinaries = append(r.EngineBinaries, b.name)
		}
	}
	if len(r.EngineBinaries) == 0 {
		r.Problems = append(r.Problems, "no IKEMEN GO program (Ikemen_GO.exe, Ikemen_GO_Linux or the macOS app) in the folder")
	}
	if b, err := os.ReadFile(filepath.Join(abs, "external", "script", "online.lua")); err == nil {
		r.ForkEngine = bytes.Contains(b, []byte("nakama.connect"))
	}
	if !r.ForkEngine {
		r.Problems = append(r.Problems, "the engine scripts are not the online fork's (external/script/online.lua has no nakama.connect)")
	}
	r.Motif = motifPath(abs)
	if text, err := os.ReadFile(filepath.Join(abs, filepath.FromSlash(r.Motif))); err != nil {
		r.Problems = append(r.Problems, "the screenpack "+r.Motif+" cannot be read")
	} else {
		r.MotifRead = true
		lines := splitLines(text)
		start, end := titleInfo(lines)
		if start < 0 {
			r.Problems = append(r.Problems, r.Motif+" has no [Title Info] section")
		}
		keys := menuKeys(lines, start, end)
		r.HasMenuNetwork = keys["menu.itemname.menunetwork"]
		for _, it := range OnlineItems {
			r.MenuItems[it] = keys["menu.itemname."+it] || keys["menu.itemname.menunetwork."+it]
		}
	}
	p := filepath.Join(abs, "data", "online", "servers.json")
	if b, err := os.ReadFile(p); err == nil {
		var f hostproto.ClientProfilesFile
		if err := json.Unmarshal(b, &f); err != nil {
			r.Problems = append(r.Problems, "data/online/servers.json is not valid: "+err.Error())
		} else {
			r.ServersJSON = &f
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return r, fmt.Errorf("gamefolder: %w", err)
	}
	if saved, err := savedJoinAddresses(abs); err == nil && len(saved) > 0 {
		r.Problems = append(r.Problems, "save/config.ini has saved Join Game addresses ("+strings.Join(saved, ", ")+"); remove them before making a zip")
	}
	return r, nil
}

// motifPath is the screenpack the game uses: [Config] Motif of save/config.ini, else
// data/system.def, relative to the game folder with "/" separators.
func motifPath(dir string) string {
	const def = "data/system.def"
	f, err := os.Open(filepath.Join(dir, "save", "config.ini"))
	if err != nil {
		return def
	}
	defer f.Close()
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(stripComment(sc.Text()))
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if section != "config" {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), "Motif") {
			v = strings.Trim(strings.TrimSpace(v), `"`)
			if v != "" {
				return filepath.ToSlash(filepath.Clean(filepath.FromSlash(strings.ReplaceAll(v, `\`, "/"))))
			}
		}
	}
	return def
}

// stripComment drops a ";" comment (outside double quotes) from an ini line.
func stripComment(s string) string {
	in := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			in = !in
		case ';':
			if !in {
				return s[:i]
			}
		}
	}
	return s
}

// splitLines splits text into lines without their line endings (a UTF-8 BOM is dropped).
func splitLines(text []byte) []string {
	text = bytes.TrimPrefix(text, []byte("\xef\xbb\xbf"))
	s := strings.ReplaceAll(string(text), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

var sectionRe = regexp.MustCompile(`^\s*\[\s*([^\]]*?)\s*\]`)

// titleInfo returns the line range of the [Title Info] section: start is the header line,
// end the first line after the section; start -1 when there is none.
func titleInfo(lines []string) (start, end int) {
	start, end = -1, len(lines)
	for i, l := range lines {
		m := sectionRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if start >= 0 {
			return start, i
		}
		if strings.EqualFold(m[1], "Title Info") {
			start = i
		}
	}
	return start, end
}

// lineKey is the lower-cased key of an active "key = value" line, or "".
func lineKey(l string) string {
	t := strings.TrimSpace(stripComment(l))
	k, _, ok := strings.Cut(t, "=")
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(k))
}

// menuKeys are the active menu.itemname keys of the section.
func menuKeys(lines []string, start, end int) map[string]bool {
	keys := map[string]bool{}
	if start < 0 {
		return keys
	}
	for _, l := range lines[start+1 : end] {
		if k := lineKey(l); strings.HasPrefix(k, "menu.itemname.") {
			keys[k] = true
		}
	}
	return keys
}

var savedIPRe = regexp.MustCompile(`^\s*IP\.`)
var localhostIPRe = regexp.MustCompile(`^\s*IP\.localhost\s*=`)

// savedJoinAddresses are the saved "IP." Join Game lines of save/config.ini (IP.localhost
// excepted), which are this PC's friends' addresses.
func savedJoinAddresses(dir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "save", "config.ini"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range splitLines(b) {
		if savedIPRe.MatchString(l) && !localhostIPRe.MatchString(l) {
			out = append(out, strings.TrimSpace(l))
		}
	}
	return out, nil
}
