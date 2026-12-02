package gamefolder

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ZipOptions are PackageZip's options.
type ZipOptions struct {
	OutDir     string // where the zips go; "" means <data root>/dist
	AndroidAPK string // the fork's APK: also make <build>-android.zip
	ProfileID  string // the servers.json profile that names the build ("" = the default one)

	// Store is this machine's data folder. It is required: the secret guards read the known
	// secrets, the creator's public keys and the latest published list from it.
	Store *store.Store
	// Exclude holds more to leave out, as package-game-zip.py's zip-exclude.txt: a file
	// (data/old.def), a folder ending in / (chars/old/), or a pattern (*.psd).
	Exclude []string
	// Platforms limits the desktop zips to these of windows, linux and macos; empty means
	// every platform whose engine program is in the folder.
	Platforms []string
}

// ErrRefused is wrapped by every PackageZip refusal (a guard, not an I/O failure).
var ErrRefused = errors.New("gamefolder: zip refused")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// Exclusions ported from nakama/server-kit/package-game-zip.py, plus this app's per-PC files.
var (
	excludedFiles = []string{
		"save/nakama_device_id",
		"save/ranked_pending.json",
		"save/stats.json",
		// Ikemen_GO -server-wizard's and -server's files
		"save/server.json",
		"save/server-client.json",
		"save/server-nakama.yml",
		"save/server-nakama-database.yml",
		// the engine's server list cache and choice (§3.9) and the local profile (§2.4.5)
		"save/online_servers_cache.json",
		"save/online_server_choice.json",
		"save/online_servers_revoked.json",
		LocalProfilePath,
	}
	excludedDirs = []string{"save/logs", "save/replays", "save/cbr", "cache", "nakama"}
	// The desktop programs, which the Android app replaces.
	desktopFiles = []string{"Ikemen_GO.exe", "Ikemen_GO_Linux", "Ikemen_GO.command", "Ikemen_GO.desktop", "ikemen-go.png"}
	desktopDirs  = []string{"lib", "I.K.E.M.E.N-Go.app"}
	// Kept as empty folders, as the release builds have them.
	keptEmptyDirs = []string{"save/logs", "save/replays"}
	// Launchers that must stay executable whatever their mode here.
	executables = []string{"Ikemen_GO_Linux", "Ikemen_GO.command"}
	junk        = []string{".DS_Store", "Thumbs.db", "desktop.ini", "__pycache__"}
	// Backups this app makes beside the files it edits.
	backupNameRe = regexp.MustCompile(`\.bak-[0-9]{8}-[0-9]{6}$`)

	// Files and folders that are refused outright: key files and secret folders.
	refusedNames = []string{"*.ikkey", "*.ikinvite", "*_ed25519.json", "delegation.json", "*.pem", "*.key", ".env"}
	refusedDirs  = []string{"secrets", "keys"}
)

// Per-platform leave-outs of the desktop zips (top-level names; lib/ by extension).
var platformLeaveOut = map[string]struct {
	files []string
	dirs  []string
	libs  func(name string) bool // lib/ files to leave out
}{
	"windows": {
		files: []string{"Ikemen_GO_Linux", "Ikemen_GO.command", "Ikemen_GO.desktop", "ikemen-go.png", "Ikemen_GO_MacOS", "Ikemen_GO_MacOSARM"},
		dirs:  []string{"I.K.E.M.E.N-Go.app"},
		libs:  func(n string) bool { return isSO(n) || strings.HasSuffix(n, ".dylib") },
	},
	"linux": {
		files: []string{"Ikemen_GO.exe", "Ikemen_GO.command", "Ikemen_GO_MacOS", "Ikemen_GO_MacOSARM"},
		dirs:  []string{"I.K.E.M.E.N-Go.app"},
		libs: func(n string) bool {
			return strings.HasSuffix(strings.ToLower(n), ".dll") || strings.HasSuffix(n, ".dylib")
		},
	},
	"macos": {
		files: []string{"Ikemen_GO.exe", "Ikemen_GO_Linux", "Ikemen_GO.desktop", "ikemen-go.png"},
		dirs:  []string{"lib"},
	},
}

var soRe = regexp.MustCompile(`\.so(\.[0-9]+)*$`)

func isSO(name string) bool { return soRe.MatchString(name) }

// platformBinary is the program whose presence makes a platform's zip.
var platformBinary = map[string][]string{
	"windows": {"Ikemen_GO.exe"},
	"linux":   {"Ikemen_GO_Linux"},
	"macos":   {"I.K.E.M.E.N-Go.app", "Ikemen_GO.command"},
}

var buildNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// maxScan is the largest file the secret scan reads (§2.4.5: every text file under 8 MiB).
const maxScan = 8 << 20

// isPublicHost ports package-game-zip.py's is_public and adds the DNS name rule: no IP
// literal, no localhost, no reserved test, example or invalid names. In test mode
// (IKEMEN_HOST_TEST=1) the test hosts *.ikemen.test count as public.
func isPublicHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if store.TestMode() && strings.HasSuffix(h, ".ikemen.test") {
		return true
	}
	if !hostproto.ValidHost(h) {
		return false
	}
	for _, s := range []string{".invalid", ".localhost", ".local", ".test", ".example", "example.com", "example.org", "example.net"} {
		if strings.HasSuffix(h, s) {
			return false
		}
	}
	return h != "localhost"
}

// zipJob is what one PackageZip run checked and will write.
type zipJob struct {
	dir      string
	dataRoot string // the ikemen-host data folder (links into it are refused)
	build    string
	files    []string // included files, relative with "/" (the shared set; platforms filter it)
	secrets  []string
}

// PackageZip makes the zips players download from the game folder dir (§1.1 step 11), a port
// of package-game-zip.py: <build>-<os>.zip for each desktop platform whose program is in the
// folder (the game folder as <build>/, without the other platforms' programs and libraries),
// and with AndroidAPK <build>-android.zip (the script's Android layout and checks). It leaves
// out the script's per-PC files plus the engine's server cache and choice, servers-local.json
// and this app's backups, and refuses (ErrRefused) when: the data folder is inside the game
// folder; a file to ship is a key file (*.ikkey, *.ikinvite, *_ed25519.json, delegation.json,
// *.pem, *.key, .env) or lies in a folder named secrets/ or keys/; a text file holds a known
// secret; the profile's or the default profile's host is not a public DNS name;
// save/config.ini has saved Join Game addresses; or servers.json's directory does not match
// this machine's creator keys and latest published list (or names a default server outside
// it). It returns the zips written.
func PackageZip(dir string, opt ZipOptions) ([]string, error) {
	if opt.Store == nil {
		return nil, errors.New("gamefolder: PackageZip needs the data folder (ZipOptions.Store)")
	}
	st := opt.Store
	abs, err := realAbs(dir)
	if err != nil {
		return nil, err
	}
	root, err := realAbs(st.Root)
	if err != nil {
		return nil, err
	}
	if within(root, abs) {
		return nil, refuse("the ikemen-host data folder is inside the game folder; move it out first")
	}
	out := opt.OutDir
	if out == "" {
		out = st.Path("dist")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	if out, err = realAbs(out); err != nil {
		return nil, err
	}
	if within(out, abs) {
		return nil, refuse("write the zip outside the game folder")
	}

	// The profile that names the build, and the default one.
	prof, file, err := serverProfile(abs, opt.ProfileID)
	if err != nil {
		return nil, err
	}
	if saved, err := savedJoinAddresses(abs); err == nil && len(saved) > 0 {
		return nil, refuse("save/config.ini has saved Join Game addresses (%s); remove those lines first", strings.Join(saved, ", "))
	}
	if err := checkDirectory(st, file); err != nil {
		return nil, err
	}

	secrets, err := publicinfo.KnownSecrets(st)
	if err != nil {
		return nil, err
	}
	job := &zipJob{dir: abs, dataRoot: root, build: prof.Build, secrets: secrets}
	if err := job.walk(opt.Exclude); err != nil {
		return nil, err
	}

	var zips []string
	plats := opt.Platforms
	if len(plats) == 0 {
		plats = desktopPlatforms
	}
	for _, p := range plats {
		bins, ok := platformBinary[p]
		if !ok {
			return nil, fmt.Errorf("gamefolder: unknown platform %q", p)
		}
		if !slices.ContainsFunc(bins, func(b string) bool { return exists(filepath.Join(abs, b)) }) {
			if len(opt.Platforms) > 0 {
				return zips, fmt.Errorf("gamefolder: no %s program in the game folder", p)
			}
			continue
		}
		name := filepath.Join(out, job.build+"-"+p+".zip")
		if err := job.write(name, job.build, func(rel string) bool { return platformKeeps(p, rel) }, nil); err != nil {
			return zips, err
		}
		zips = append(zips, name)
	}
	if opt.AndroidAPK != "" {
		if err := checkAPK(abs, opt.AndroidAPK); err != nil {
			return zips, err
		}
		top := job.build + "-Android"
		name := filepath.Join(out, job.build+"-android.zip")
		extra := func(zw *zip.Writer) error {
			if err := addFile(zw, opt.AndroidAPK, top+"/ikemen-go.apk", 0o644); err != nil {
				return err
			}
			title := prof.Name
			if title == "" {
				title = job.build
			}
			h := &zip.FileHeader{Name: top + "/READ ME - ANDROID.txt", Method: zip.Deflate, Modified: time.Now()}
			h.SetMode(0o644)
			w, err := zw.CreateHeader(h)
			if err != nil {
				return err
			}
			_, err = io.WriteString(w, strings.ReplaceAll(fmt.Sprintf(androidReadme, title, job.build, job.build, job.build), "\n", "\r\n"))
			return err
		}
		if err := job.write(name, top+"/"+job.build, androidKeeps, extra); err != nil {
			return zips, err
		}
		zips = append(zips, name)
	}
	if len(zips) == 0 {
		return nil, errors.New("gamefolder: no engine program in the game folder, so no zip was made")
	}
	return zips, nil
}

const androidReadme = `%s (%s) for Android
Needs Android 14 or newer, on a 64-bit (arm64) phone or tablet.

1. Put the %s folder on the device: unzip this file on it (for example
   into Download), or copy the folder over from a computer.
2. Install ikemen-go.apk. Android asks to allow installing apps from your
   file manager or browser: allow it. If another Ikemen GO app is installed,
   uninstall it first.
3. Open Ikemen GO. Android shows "All files access": turn it on for
   Ikemen GO, then go back.
4. In the folder picker, open the %s folder, tap "Use this folder",
   then "Allow". The game starts from that folder.

To pick another folder later, tap the gear at the top left, then
"Select Game Folder" (or the "Select Game Folder" button beside the gear,
shown for the first 5 seconds after the app starts).
`

func realAbs(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r, nil
	}
	return abs, nil
}

// within tells whether p is base or below it.
func within(p, base string) bool {
	rel, err := filepath.Rel(base, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// serverProfile is the script's server_profile: the profile by id (or the default), both with
// public hosts, and a build that can name the zip.
func serverProfile(dir, id string) (hostproto.ClientProfile, hostproto.ClientProfilesFile, error) {
	var f hostproto.ClientProfilesFile
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ServersJSONPath)))
	if err != nil {
		return hostproto.ClientProfile{}, f, fmt.Errorf("gamefolder: %w", err)
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return hostproto.ClientProfile{}, f, fmt.Errorf("gamefolder: %s: %w", ServersJSONPath, err)
	}
	find := func(id string) (hostproto.ClientProfile, bool) {
		for _, p := range f.Servers {
			if p.ID == id {
				return p, true
			}
		}
		return hostproto.ClientProfile{}, false
	}
	def, ok := find(f.Default)
	if !ok {
		return def, f, refuse("%s: no profile named by default (%q)", ServersJSONPath, f.Default)
	}
	if !isPublicHost(def.Host) {
		return def, f, refuse("%s: the default profile (%s) names %q, not a public server", ServersJSONPath, def.ID, def.Host)
	}
	p := def
	if id != "" {
		if p, ok = find(id); !ok {
			return p, f, refuse("%s has no profile %s", ServersJSONPath, id)
		}
		if !isPublicHost(p.Host) {
			return p, f, refuse("%s: the profile %s names %q, not a public server", ServersJSONPath, p.ID, p.Host)
		}
	}
	if !buildNameRe.MatchString(p.Build) {
		return p, f, refuse("%s: the build %q cannot name the zip", ServersJSONPath, p.Build)
	}
	return p, f, nil
}

// checkDirectory compares servers.json's directory with this machine's creator keys and the
// latest list it published.
func checkDirectory(st *store.Store, f hostproto.ClientProfilesFile) error {
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return err
	}
	d := f.Directory
	if d == nil {
		if len(ck.Roots) > 0 {
			return refuse("%s has no directory: write the game profile first", ServersJSONPath)
		}
		return nil
	}
	if len(ck.Roots) == 0 {
		return refuse("%s has a directory, but this computer holds no creator keys to check it with", ServersJSONPath)
	}
	if err := d.Validate(); err != nil {
		return refuse("%s's directory is not valid (%v): write the game profile again", ServersJSONPath, err)
	}
	if !sameSet(d.Keys, ck.Roots) || !sameSet(d.RecoveryKeys, ck.Recovery) {
		return refuse("%s's directory keys are not this computer's creator keys: write the game profile again", ServersJSONPath)
	}
	if d.Snapshot == nil {
		return refuse("%s's directory has no snapshot of the signed list", ServersJSONPath)
	}
	latest, err := latestPublished(st)
	if err != nil {
		return refuse("no published list to compare the snapshot with: %v", err)
	}
	got, err := d.Snapshot.PayloadBytes()
	if err != nil {
		return refuse("%s: snapshot: %v", ServersJSONPath, err)
	}
	want, err := latest.PayloadBytes()
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return refuse("%s's snapshot is not the latest published list: write the game profile again", ServersJSONPath)
	}
	var l hostproto.ServerList
	if err := json.Unmarshal(got, &l); err != nil {
		return refuse("%s: snapshot: %v", ServersJSONPath, err)
	}
	if !slices.ContainsFunc(l.Servers, func(e hostproto.ServerEntry) bool { return e.ID == f.Default }) {
		return refuse("the default profile %s is not in the signed list", f.Default)
	}
	if d.MinSeq != l.Seq {
		return refuse("%s's directory min_seq is not the snapshot's seq", ServersJSONPath)
	}
	if d.ListID != l.ListID {
		return refuse("%s's directory list_id is not the signed list's", ServersJSONPath)
	}
	return nil
}

// latestPublished reads creator/published/<seq>.json for creator/list.json's seq.
func latestPublished(st *store.Store) (hostproto.Envelope, error) {
	b, err := os.ReadFile(st.Path("creator", "list.json"))
	if err != nil {
		return hostproto.Envelope{}, err
	}
	var h struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return hostproto.Envelope{}, err
	}
	if h.Seq == 0 {
		return hostproto.Envelope{}, errors.New("nothing published yet")
	}
	b, err = os.ReadFile(st.Path("creator", "published", strconv.FormatInt(h.Seq, 10)+".json"))
	if err != nil {
		return hostproto.Envelope{}, err
	}
	return hostproto.UnmarshalEnvelope(b)
}

func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	sort.Strings(x)
	sort.Strings(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// containsFold tells whether list holds s, ignoring case: on Windows and macOS "Save/Stats.json"
// is the same file as "save/stats.json", and leaving out more never ships a per-PC file.
func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

// pattern is one zip-exclude.txt line, matched like Python's fnmatch.fnmatch (which the
// script uses): "*" also matches "/", "?" one character, "[...]" a set ("[!...]" negated);
// case is ignored on Windows, as os.path.normcase does there. dir: the line ends in "/".
type pattern struct {
	re  *regexp.Regexp
	dir bool
}

func compilePatterns(lines []string) []pattern {
	var out []pattern
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, pattern{re: regexp.MustCompile(fnmatchRegexp(l)), dir: strings.HasSuffix(l, "/")})
	}
	return out
}

// fnmatchRegexp is Python's fnmatch.translate.
func fnmatchRegexp(pattern string) string {
	pat := []rune(pattern)
	var b strings.Builder
	b.WriteString(`(?s`)
	if runtime.GOOS == "windows" {
		b.WriteString(`i`)
	}
	b.WriteString(`)^`)
	for i := 0; i < len(pat); {
		c := pat[i]
		i++
		switch c {
		case '*':
			b.WriteString(`.*`)
		case '?':
			b.WriteString(`.`)
		case '[':
			j := i
			if j < len(pat) && pat[j] == '!' {
				j++
			}
			if j < len(pat) && pat[j] == ']' {
				j++
			}
			for j < len(pat) && pat[j] != ']' {
				j++
			}
			if j >= len(pat) {
				b.WriteString(`\[`)
				continue
			}
			set := string(pat[i:j])
			i = j + 1
			b.WriteByte('[')
			if strings.HasPrefix(set, "!") {
				b.WriteByte('^')
				set = set[1:]
			} else if strings.HasPrefix(set, "^") {
				b.WriteString(`\^`)
				set = set[1:]
			}
			b.WriteString(strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(set))
			b.WriteByte(']')
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString(`$`)
	return b.String()
}

// excluded is the script's excluded(): a per-PC file, or a user pattern. A per-PC file's
// leftovers count as the file: the engine writes them through <name>.tmp and a rename, so a
// crash or a full disk can leave save/ranked_pending.json.tmp (pending ranked claims, maybe a
// device id) behind. Temporary files under save/ (*.tmp, .<name>.tmp-<random>) never ship.
func excluded(rel, name string, patterns []pattern) bool {
	if containsFold(excludedFiles, rel) || backupNameRe.MatchString(name) || strings.HasPrefix(strings.ToLower(name), "servers.json.bak-") {
		return true
	}
	lower, lname := strings.ToLower(rel), strings.ToLower(name)
	for _, f := range excludedFiles {
		if strings.HasPrefix(lower, strings.ToLower(f)+".") {
			return true
		}
	}
	if strings.HasPrefix(lower, "save/") && (strings.HasSuffix(lname, ".tmp") || strings.Contains(lname, ".tmp-")) {
		return true
	}
	for _, p := range patterns {
		if !p.dir && (p.re.MatchString(rel) || p.re.MatchString(name)) {
			return true
		}
	}
	return false
}

// excludedDir is the script's excluded_dir() (the Android desktop folders are the zip's filter).
func excludedDir(rel string, patterns []pattern) bool {
	if containsFold(excludedDirs, rel) {
		return true
	}
	for _, p := range patterns {
		if p.dir && p.re.MatchString(rel+"/") {
			return true
		}
	}
	return false
}

func refusedName(name string) bool {
	for _, p := range refusedNames {
		if m, _ := path.Match(p, strings.ToLower(name)); m {
			return true
		}
	}
	return false
}

// walk lists the files to ship and runs the refusal guards on them.
func (j *zipJob) walk(lines []string) error {
	patterns := compilePatterns(lines)
	return filepath.WalkDir(j.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(j.dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		name := d.Name()
		if slices.Contains(junk, name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if excludedDir(rel, patterns) {
				return filepath.SkipDir
			}
			if slices.Contains(refusedDirs, strings.ToLower(name)) {
				return refuse("%s/ is a folder named %s: keys and secrets never go into a zip", rel, name)
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			fi, err := os.Stat(p)
			if err != nil {
				return refuse("%s is a broken link", rel)
			}
			if fi.IsDir() {
				return refuse("%s is a link to a folder: replace it with the folder itself", rel)
			}
			// A link is stored as the file it names: never one of this app's own files
			// (an encrypted root key, a key or secret file under any name).
			if target, err := filepath.EvalSymlinks(p); err != nil || within(target, j.dataRoot) {
				return refuse("%s is a link into the ikemen-host data folder", rel)
			}
		} else if !d.Type().IsRegular() {
			return nil
		}
		if excluded(rel, name, patterns) {
			return nil
		}
		if refusedName(name) {
			return refuse("%s is a key or secret file", rel)
		}
		if err := j.scan(p, rel); err != nil {
			return err
		}
		j.files = append(j.files, rel)
		return nil
	})
}

// scan refuses a text file (valid UTF-8, under 8 MiB) holding a known secret.
func (j *zipJob) scan(p, rel string) error {
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	if fi.Size() >= maxScan || len(j.secrets) == 0 {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if !utf8.Valid(b) {
		return nil
	}
	if err := hostproto.RejectSecrets(b, j.secrets); err != nil {
		return refuse("%s holds a secret of this computer (%v)", rel, err)
	}
	return nil
}

// platformKeeps filters the shared file list for one desktop platform's zip.
func platformKeeps(plat, rel string) bool {
	lo := platformLeaveOut[plat]
	top, rest, nested := strings.Cut(rel, "/")
	if !nested && slices.Contains(lo.files, top) {
		return false
	}
	if nested && slices.Contains(lo.dirs, top) {
		return false
	}
	if nested && top == "lib" && lo.libs != nil && lo.libs(path.Base(rest)) {
		return false
	}
	return true
}

// androidKeeps is the script's Android filter: no desktop programs or folders.
func androidKeeps(rel string) bool {
	top, _, nested := strings.Cut(rel, "/")
	if !nested && slices.Contains(desktopFiles, top) {
		return false
	}
	return !(nested && slices.Contains(desktopDirs, top))
}

// write makes one zip: the kept files under top/, the kept empty folders, and extra entries.
func (j *zipJob) write(name, top string, keep func(rel string) bool, extra func(*zip.Writer) error) (err error) {
	tmp := name + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(tmp)
		}
	}()
	zw := zip.NewWriter(f)
	for _, d := range keptEmptyDirs {
		if !exists(filepath.Join(j.dir, filepath.FromSlash(d))) {
			continue
		}
		h := &zip.FileHeader{Name: top + "/" + d + "/", Method: zip.Store, Modified: time.Now()}
		h.SetMode(fs.ModeDir | 0o755)
		if _, err := zw.CreateHeader(h); err != nil {
			return err
		}
	}
	for _, rel := range j.files {
		if !keep(rel) {
			continue
		}
		// rw-r--r--, or rwxr-xr-x for programs: never group- or world-writable (on Windows
		// every file reads as 0666).
		mode := fs.FileMode(0o644)
		if fi, err := os.Stat(filepath.Join(j.dir, filepath.FromSlash(rel))); err == nil && fi.Mode().Perm()&0o111 != 0 {
			mode = 0o755
		}
		if slices.Contains(executables, rel) || strings.Contains("/"+rel, "/Contents/MacOS/") {
			mode = 0o755
		}
		if err := addFile(zw, filepath.Join(j.dir, filepath.FromSlash(rel)), top+"/"+rel, mode); err != nil {
			return err
		}
	}
	if extra != nil {
		if err := extra(zw); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// addFile adds the file at src (a link is stored as the file it names) as name.
func addFile(zw *zip.Writer, src, name string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Deflate
	h.SetMode(mode)
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, in)
	return err
}

var vcsRevisionRe = regexp.MustCompile(`vcs\.revision=([0-9a-f]{40})`)

func engineRevision(b []byte) string {
	if m := vcsRevisionRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// checkAPK is the script's check_apk: the app must not overwrite the game folder's scripts on
// its first start, and must be the same engine as the desktop programs.
func checkAPK(dir, apk string) error {
	zr, err := zip.OpenReader(apk)
	if err != nil {
		return refuse("no APK at %s", apk)
	}
	defer zr.Close()
	var libmain []byte
	for _, f := range zr.File {
		switch {
		case strings.HasPrefix(f.Name, "assets/external/script/") && !strings.HasSuffix(f.Name, "/"):
			rel := strings.TrimPrefix(f.Name, "assets/")
			local, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil {
				return refuse("the APK's %s differs from the game folder's: on its first start the app would copy its own files over the game", rel)
			}
			b, err := readZipFile(f)
			if err != nil {
				return err
			}
			if !bytes.Equal(local, b) {
				return refuse("the APK's %s differs from the game folder's: on its first start the app would copy its own files over the game", rel)
			}
		case f.Name == "lib/arm64-v8a/libmain.so":
			if libmain, err = readZipFile(f); err != nil {
				return err
			}
		}
	}
	pc, err := os.ReadFile(filepath.Join(dir, "Ikemen_GO_Linux"))
	if err != nil {
		return refuse("the APK check compares with Ikemen_GO_Linux, which is not in the game folder")
	}
	apkRev, pcRev := engineRevision(libmain), engineRevision(pc)
	if apkRev == "" || apkRev != pcRev {
		return refuse("the APK is engine %q, the desktop programs %q: use the APK of the same release", apkRev, pcRev)
	}
	return nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 512<<20))
}
