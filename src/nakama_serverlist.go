package main

// The game's signed server list (nakama/hostproto, spec §2.3): a game's
// data/online/servers.json may hold a "directory" with the creator's keys,
// the list's URLs and a signed snapshot of the list. The game then offers
// the creator's regional servers beside the shipped profiles: it checks
// every list it downloads with hostproto.VerifyList, keeps the last one in
// save/online_servers_cache.json, pings the servers (only once the player
// agreed to), picks the nearest and remembers the player's choice in
// save/online_server_choice.json. A file without a directory works as it
// always did: the shipped profiles only, and no network request.
//
// Players sign in on a listed server with a device id derived for its host
// and port (nakamaDeviceIDFor), never with the install's own id, unless the
// entry is one of the shipped install-scoped servers.
//
// The player can also add servers of their own (unofficial servers,
// nakama_serveradded.go): offered after the official ones, never picked
// automatically.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const (
	serverListCachePath   = "save/online_servers_cache.json"
	serverListRevokedPath = "save/online_servers_revoked.json"
	serverChoicePath      = "save/online_server_choice.json"

	// List downloads: at most serverListParallel at once, each within
	// serverListTimeout and serverListMaxBytes, no redirects.
	serverListParallel = 3
	serverListMaxBytes = 256 << 10
	// A refresh downloads the list at most once per serverListInterval
	// unless forced.
	serverListInterval = 30 * time.Minute
	// After expires_at a list is shown as not updated; after this much
	// more its own entries are hidden and only the shipped servers stay.
	serverListHideAfter = 30 * 24 * time.Hour

	// Pings: a warm-up GET of /healthcheck, then serverPingTimed timed
	// GETs (the result is the fastest), each within serverPingTimeout; at
	// most serverPingParallel servers at once and serverPingDeadline for
	// all of them.
	serverPingTimed    = 3
	serverPingParallel = 8

	// An automatic choice that never signed in is kept this long.
	serverChoiceKeep = 7 * 24 * time.Hour
	// After a pick in which no server answered, serverReady does not start
	// another one for this long: the game goes on with the shipped default
	// instead of pinging again and again while it waits.
	serverNoAnswerRetry = time.Minute
	// A server this many ms faster than the chosen one, in serverBetterRuns
	// refreshes in a row, is shown as a closer server.
	serverBetterMs   = 40
	serverBetterRuns = 3

	serverSourceShipped = "shipped"
	serverSourceList    = "list"
)

// The time limits (variables so that tests can shorten them).
var (
	serverListTimeout  = 6 * time.Second
	serverPingTimeout  = 3 * time.Second
	serverPingDeadline = 6 * time.Second
)

// errServerListRedirect refuses redirects: a list or a ping goes only
// where the directory or the list says.
var errServerListRedirect = errors.New("redirects are not followed")

// nakamaTestNetwork maps host names to local addresses and trusts a test
// CA. It is set only in builds with -tags nakamatest, from
// IKEMEN_NAKAMA_TEST_RESOLVE and IKEMEN_NAKAMA_TEST_CA
// (nakama_serverlist_nakamatest.go); release builds never have it.
type nakamaTestNetwork struct {
	// resolve maps "host:port" or "host" (lower case) to "ip:port".
	resolve map[string]string
	roots   *x509.CertPool
}

var nakamaTestNet *nakamaTestNetwork

// dialContext dials addr, or the address resolve maps it to.
func (t *nakamaTestNetwork) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		host = strings.ToLower(host)
		if to, ok := t.resolve[host+":"+port]; ok {
			addr = to
		} else if to, ok := t.resolve[host]; ok {
			addr = to
		}
	}
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

// dialTLS is the Nakama socket's dial in a test build: through
// dialContext, with TLS against the test CA when useTLS.
func (t *nakamaTestNetwork) dialTLS(ctx context.Context, addr, serverName string, useTLS bool) (net.Conn, error) {
	conn, err := t.dialContext(ctx, "tcp", addr)
	if err != nil || !useTLS {
		return conn, err
	}
	tc := tls.Client(conn, &tls.Config{ServerName: serverName, RootCAs: t.roots, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return tc, nil
}

// serverListCache is save/online_servers_cache.json (§3.9): the last list
// accepted and the trust state VerifyList returned with it.
type serverListCache struct {
	V         int                  `json:"v"`
	ListID    string               `json:"list_id"`
	FetchedAt time.Time            `json:"fetched_at"`
	Source    string               `json:"source"`
	Envelope  *hostproto.Envelope  `json:"envelope"`
	Trust     hostproto.TrustState `json:"trust"`
}

// serverListRevoked is save/online_servers_revoked.json: the revoked keys
// of a list, kept apart so that a cache discarded for a parse error cannot
// bring a revoked key back.
type serverListRevoked struct {
	V       int      `json:"v"`
	ListID  string   `json:"list_id"`
	Revoked []string `json:"revoked"`
}

// serverChoice is save/online_server_choice.json (§3.9).
type serverChoice struct {
	V    int    `json:"v"`
	Mode string `json:"mode"` // "auto" or "manual"
	// AutoAllowed is the answer to the first-run notice: nil until asked.
	AutoAllowed *bool          `json:"auto_allowed,omitempty"`
	ServerID    string         `json:"server_id"`
	PickedAt    time.Time      `json:"picked_at,omitzero"`
	ListSeq     int64          `json:"list_seq"`
	LoggedIn    bool           `json:"logged_in"`
	PingsMs     map[string]int `json:"pings_ms,omitempty"`
	Better      struct {
		ID    string `json:"id"`
		Count int    `json:"count"`
	} `json:"better"`
	// CloserCheck is the one-time check for a player who stays on a
	// sticky automatic choice (an account made before the game had a
	// server list): "" not asked for, closerCheckDue once they allowed the
	// pings, closerCheckDone once the pings answered.
	CloserCheck string `json:"closer_check,omitempty"`
	// RegionGuessed: the one-time move of an automatic choice to the
	// region row of its server that the time zone gives
	// (regionGuessMoveLocked) has run.
	RegionGuessed bool `json:"region_guessed,omitempty"`
}

const (
	serverModeAuto   = "auto"
	serverModeManual = "manual"

	closerCheckDue  = "due"
	closerCheckDone = "done"
)

// serverCandidate is a server the player may play on: a shipped profile of
// the game's build, or an active entry of the signed list.
type serverCandidate struct {
	Profile     NakamaServerProfile
	RegionLabel string
	Operator    string
	Source      string // serverSourceShipped, serverSourceList or serverSourceAdded
}

// serverDirectory is the client side of a game's server list: the shipped
// profiles, the directory and the list accepted last, the pings and the
// player's choice. serverDirectoryFor returns the one of the profiles file
// in use. Its methods are safe for concurrent use: refreshes and pings run
// in their own goroutines.
type serverDirectory struct {
	path    string // resolved profiles file
	raw     []byte // its contents, to notice a change
	saveDir string // the game's save/ folder

	// now, netw and notify are fixed after creation (tests set them).
	now    func() time.Time
	netw   serverNetwork
	notify func() // after the state changed (the "servers" event)
	// regionGuess is the time zone's region id, "" for none
	// (regionGuessFunc; tests replace it).
	regionGuess func() string

	mu       sync.Mutex
	profiles *NakamaServerProfiles
	dir      *hostproto.Directory // nil: no directory, or an invalid one
	anchors  hostproto.TrustAnchors
	trust    hostproto.TrustState
	list     *hostproto.ServerList // the list in use, nil when none
	source   string                // where it came from ("snapshot", a URL, "cache")
	fetched  time.Time             // the last download attempt
	choice   serverChoice
	hasFile  bool // the choice file exists (or was written)
	pings    map[string]int
	busy     bool      // a refresh is running (startRefresh)
	wantPing bool      // a refresh asked for pings while another one ran
	fetching bool      // the refresh downloads the list
	pinging  bool      // the refresh pings the servers (not for a pick)
	picking  bool      // an automatic pick is running (serverReady is false)
	ran      bool      // a refresh or a pick has ended: the state is "ready"
	checked  bool      // the closer check started in this run (serverReady starts it once)
	noAnswer time.Time // when the last pick had no answer from any server (zero: it had one)
	notice   string
	noticeID int
	names    map[string]string // id -> name of every server seen, for notices
	added    []addedServer     // the player's own servers (nakama_serveradded.go)
}

// serverNetwork is how the directory reaches servers: the dialer and the
// trusted CAs (nil: the system's). Tests and nakamatest builds replace
// them.
type serverNetwork struct {
	dial  func(ctx context.Context, network, addr string) (net.Conn, error)
	roots *x509.CertPool
}

var (
	serverDirMu sync.Mutex
	serverDir   *serverDirectory
	// serverDirNotify is called when a directory's state changes; the Lua
	// API sets it to emit the "servers" event.
	serverDirNotify func()
)

// serverDirectoryFor returns the server directory of a profiles file
// (data/online/servers.json or -nakama-config), loading it again when the
// file changed. The file is read on every call, as the profiles always
// were on every nakama.connect().
func serverDirectoryFor(profilesPath string) (*serverDirectory, error) {
	resolved := resolveNakamaProfilePath(profilesPath)
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("read Nakama server profiles %q: %w", resolved, err)
	}
	serverDirMu.Lock()
	defer serverDirMu.Unlock()
	if serverDir != nil && serverDir.path == resolved && bytes.Equal(serverDir.raw, data) {
		return serverDir, nil
	}
	profiles, err := parseNakamaServerProfiles(resolved, data)
	if err != nil {
		return nil, err
	}
	netw := serverNetwork{}
	if nakamaTestNet != nil {
		netw = serverNetwork{dial: nakamaTestNet.dialContext, roots: nakamaTestNet.roots}
	}
	serverDir = newServerDirectory(resolved, data, profiles, filepath.Join(sys.baseDir, "save"), time.Now, netw, func() {
		if serverDirNotify != nil {
			serverDirNotify()
		}
	})
	return serverDir, nil
}

// currentServerDirectory is the directory last loaded, or nil.
func currentServerDirectory() *serverDirectory {
	serverDirMu.Lock()
	defer serverDirMu.Unlock()
	return serverDir
}

// newServerDirectory sets up the directory of profiles (§2.3 Load): the
// anchors from its directory, then the cached list checked again with
// hostproto.VerifyCached, or else the directory's snapshot verified like a
// download; and the player's choice. Nothing here uses the network.
func newServerDirectory(path string, raw []byte, profiles *NakamaServerProfiles, saveDir string, now func() time.Time, netw serverNetwork, notify func()) *serverDirectory {
	d := &serverDirectory{
		path: path, raw: raw, saveDir: saveDir, now: now, netw: netw, notify: notify, regionGuess: regionGuessFunc,
		profiles: profiles, pings: map[string]int{}, names: map[string]string{},
	}
	for _, p := range profiles.Servers {
		d.names[p.ID] = p.Name
	}
	d.loadChoice()
	d.loadAdded()
	if profiles.Directory == nil {
		return d
	}
	anchors, err := profiles.Directory.Anchors()
	if err != nil {
		log.Printf("Server list: the directory of %s is not usable: %v", path, err)
		return d
	}
	d.dir = profiles.Directory
	d.anchors = anchors
	revoked := d.loadRevoked()
	cache, cacheErr := d.loadCache()
	switch {
	case cacheErr == nil && cache.Envelope != nil:
		st := cache.Trust
		st.LearnedRoots = validKeys(st.LearnedRoots)
		st.Revoked = unionStrings(validKeys(st.Revoked), revoked)
		l, err := hostproto.VerifyCached(*cache.Envelope, anchors, st)
		if err == nil {
			d.setList(&l, st, "cache")
			break
		}
		log.Printf("Server list: the cached list is not used: %v", err)
		// The snapshot then, from the cached state (a newer zip over an
		// older save folder), else from its key changes alone: a revoked
		// key is never trusted again. With neither, the cached state stays.
		switch {
		case d.useSnapshot(st):
		case d.useSnapshot(hostproto.TrustState{LearnedRoots: st.LearnedRoots, Revoked: st.Revoked}):
			// The snapshot is older than the list the damaged cache held:
			// it is shown, but no list older than that one is taken again
			// (unless its seq cannot be a real one: at most 2 days ahead,
			// §3.1). Seq one below with no payload hash accepts that list,
			// whose hash may be what was damaged, and any newer one.
			if st.Seq > d.trust.Seq+1 && st.Seq <= d.now().Unix()+2*86400 {
				d.trust.Seq, d.trust.PayloadHash, d.trust.Signer = st.Seq-1, "", st.Signer
			}
		default:
			d.trust = st
		}
	default:
		if cacheErr != nil && !errors.Is(cacheErr, os.ErrNotExist) {
			log.Printf("Server list: the cache is not used: %v", cacheErr)
		}
		st := hostproto.TrustState{Revoked: revoked}
		if !d.useSnapshot(st) {
			d.trust = st
		}
	}
	return d
}

// useSnapshot takes the directory's snapshot as the list in use when
// VerifyList accepts it from st, and tells whether it did.
func (d *serverDirectory) useSnapshot(st hostproto.TrustState) bool {
	if d.dir.Snapshot == nil {
		return false
	}
	l, nst, err := hostproto.VerifyList(*d.dir.Snapshot, d.anchors, st, d.now())
	if err != nil {
		log.Printf("Server list: the snapshot in %s is not used: %v", d.path, err)
		return false
	}
	d.setList(&l, nst, "snapshot")
	return true
}

// setList makes l (accepted with st) the list in use. d.mu is held, or d
// is not shared yet.
func (d *serverDirectory) setList(l *hostproto.ServerList, st hostproto.TrustState, source string) {
	d.list = l
	d.trust = st
	d.source = source
	for _, s := range l.Servers {
		d.names[s.ID] = s.Name
	}
}

func unionStrings(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// validKeys drops the entries of a key list from a save file that are not
// public keys, so a damaged file cannot make every list fail to verify.
func validKeys(keys []string) []string {
	out := []string{}
	for _, k := range keys {
		if _, err := hostproto.ParsePublicKey(k); err == nil && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func (d *serverDirectory) file(rel string) string {
	return filepath.Join(d.saveDir, filepath.Base(rel))
}

func (d *serverDirectory) loadCache() (serverListCache, error) {
	var c serverListCache
	data, err := os.ReadFile(d.file(serverListCachePath))
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", serverListCachePath, err)
	}
	if c.V != 1 {
		return c, fmt.Errorf("%s: version %d", serverListCachePath, c.V)
	}
	if c.ListID != d.anchors.ListID {
		return c, fmt.Errorf("%s is of list %q, not %q: %w", serverListCachePath, c.ListID, d.anchors.ListID, os.ErrNotExist)
	}
	return c, nil
}

// loadRevoked reads the revoked keys kept for this list, even from a cache
// that no longer parses.
func (d *serverDirectory) loadRevoked() []string {
	var out []string
	var r serverListRevoked
	if data, err := os.ReadFile(d.file(serverListRevokedPath)); err == nil && json.Unmarshal(data, &r) == nil && r.ListID == d.anchors.ListID {
		out = unionStrings(out, validKeys(r.Revoked))
	}
	// A cache whose envelope is broken may still hold its trust state.
	var partial struct {
		ListID string `json:"list_id"`
		Trust  struct {
			Revoked []string `json:"revoked"`
		} `json:"trust"`
	}
	if data, err := os.ReadFile(d.file(serverListCachePath)); err == nil && json.Unmarshal(data, &partial) == nil && partial.ListID == d.anchors.ListID {
		out = unionStrings(out, validKeys(partial.Trust.Revoked))
	}
	return out
}

func (d *serverDirectory) loadChoice() {
	data, err := os.ReadFile(d.file(serverChoicePath))
	if err != nil {
		// A player who signed in before this game had a server list has an
		// account on the shipped default: keep them there (sticky), as if
		// they had signed in on a choice, rather than move them to a new
		// account on a nearer server. Kept in memory until a choice is saved.
		// They are still asked the first-run question (view's PickDue);
		// a yes runs the closer check once (closerCheckLocked).
		if d.profiles.Directory != nil {
			if id, err := os.ReadFile(d.file("save/nakama_device_id")); err == nil && len(strings.TrimSpace(string(id))) >= 10 {
				d.choice = serverChoice{V: 1, Mode: serverModeAuto, ServerID: d.shippedDefault().ID, LoggedIn: true}
			}
		}
		return
	}
	var c serverChoice
	if err := json.Unmarshal(data, &c); err != nil || c.V != 1 {
		log.Printf("Server list: %s is not used: %v", serverChoicePath, err)
		return
	}
	d.choice = c
	d.hasFile = true
	for id, ms := range c.PingsMs {
		d.pings[id] = ms
	}
}

// writeJSON writes v to the save file rel through a temporary file.
func (d *serverDirectory) writeJSON(rel string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	path := d.file(rel)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// saveChoiceLocked writes the choice file. d.mu is held.
func (d *serverDirectory) saveChoiceLocked() {
	d.choice.V = 1
	if d.choice.Mode == "" {
		d.choice.Mode = serverModeAuto
	}
	if err := d.writeJSON(serverChoicePath, d.choice); err != nil {
		log.Printf("Server list: cannot save the server choice: %v", err)
		return
	}
	d.hasFile = true
}

func (d *serverDirectory) changed() {
	if d.notify != nil {
		d.notify()
	}
}

// ---------------------------------------------------------------------------
// Candidates and the choice

// shippedDefault is the shipped default profile.
func (d *serverDirectory) shippedDefault() NakamaServerProfile {
	p, _ := d.profiles.Find("")
	return p
}

// listUsableLocked tells whether the list's entries may be offered: there
// is a list, the directory is not disabled, the list is of this game and
// build, and not more than serverListHideAfter past its expiry.
func (d *serverDirectory) listUsableLocked() (hostproto.GameSettings, bool) {
	if d.list == nil || d.disabledLocked() {
		return hostproto.GameSettings{}, false
	}
	gs, err := d.list.GameSettings()
	if err != nil {
		return gs, false
	}
	def := d.shippedDefault()
	if gs.Game != def.Game || gs.Build != def.Build {
		return gs, false
	}
	if d.now().After(d.list.ExpiresAt.Add(serverListHideAfter)) {
		return gs, false
	}
	return gs, true
}

// disabledLocked tells whether every key the directory trusted is revoked.
func (d *serverDirectory) disabledLocked() bool {
	return d.dir != nil && d.anchors.Disabled(d.trust)
}

// entryScope is a list entry's device id scope: "install" only when its
// host and port are those of a shipped install-scoped profile, so a list
// can never send the install's id to a new host, whatever id it uses.
func (d *serverDirectory) entryScope(host string, port int) string {
	for _, p := range d.profiles.Servers {
		if p.DeviceIDScope != "" && p.DeviceIDScope != hostproto.DeviceIDScopeInstall {
			continue
		}
		pp := p.Port
		if pp == 0 {
			pp = 7350
		}
		if strings.EqualFold(strings.TrimSpace(p.Host), host) && pp == port {
			return hostproto.DeviceIDScopeInstall
		}
	}
	return hostproto.DeviceIDScopeServer
}

// candidatesLocked are the servers the player may play on (§2.3
// Candidates): the shipped profiles of the default's game and build, then
// the list's active entries when the list is usable; a list entry replaces
// a shipped profile of the same id. The servers the player added come
// last, except one whose address an official server has now (that one is
// offered instead).
func (d *serverDirectory) candidatesLocked() (out []serverCandidate) {
	out = d.officialCandidatesLocked()
	if room, _, ok := d.roomCandidate(); ok {
		defer func() { out = append(out, room) }()
	}
	if len(d.added) == 0 {
		return out
	}
	// The official addresses: every shipped profile's (of any game or
	// build) and every entry of the usable list, paused ones included.
	official := map[string]bool{}
	for _, p := range d.profiles.Servers {
		official[hostPortKey(p.Host, p.Port)] = true
	}
	if _, ok := d.listUsableLocked(); ok {
		for _, e := range d.list.Servers {
			official[hostPortKey(e.Host, e.Port)] = true
		}
	}
	for _, a := range d.added {
		if findCandidateIndex(out, a.ID) >= 0 || official[hostPortKey(a.Host, a.Port)] {
			continue
		}
		out = append(out, serverCandidate{Profile: d.addedProfile(a), Source: serverSourceAdded})
	}
	return out
}

// officialCandidatesLocked are candidatesLocked's official servers: the
// shipped profiles and the list's entries. d.mu is held.
func (d *serverDirectory) officialCandidatesLocked() []serverCandidate {
	def := d.shippedDefault()
	var out []serverCandidate
	index := map[string]int{}
	add := func(c serverCandidate) {
		if i, ok := index[c.Profile.ID]; ok {
			out[i] = c
			return
		}
		index[c.Profile.ID] = len(out)
		out = append(out, c)
	}
	for _, p := range d.profiles.Servers {
		if p.ID == def.ID || (p.Game == def.Game && p.Build == def.Build) {
			add(serverCandidate{Profile: p, RegionLabel: p.RegionLabel, Source: serverSourceShipped})
		}
	}
	gs, ok := d.listUsableLocked()
	if !ok {
		return out
	}
	for _, s := range d.list.Servers {
		if s.Status != hostproto.StatusActive {
			continue
		}
		add(serverCandidate{
			Profile: NakamaServerProfile{
				ID: s.ID, Name: s.Name, Host: s.Host, Port: s.Port, ServerKey: s.ServerKey, SSL: s.SSL,
				Status: true, Game: gs.Game, Build: gs.Build, Region: s.Region, RegionLabel: s.RegionLabel,
				STUNServers:   slices.Clone(gs.StunServers),
				DeviceIDScope: d.entryScope(s.Host, s.Port),
			},
			RegionLabel: s.RegionLabel,
			Operator:    s.Operator,
			Source:      serverSourceList,
		})
	}
	return out
}

func findCandidate(cands []serverCandidate, id string) (serverCandidate, bool) {
	if i := findCandidateIndex(cands, id); i >= 0 {
		return cands[i], true
	}
	return serverCandidate{}, false
}

func findCandidateIndex(cands []serverCandidate, id string) int {
	for i, c := range cands {
		if c.Profile.ID == id {
			return i
		}
	}
	return -1
}

// Siblings are official candidates at one host and port: one server with
// a row per region (shipped profiles; a signed list refuses a host:port
// listed twice). They share the account and the ranking, and ping the
// same, so they count as one server for pings, the automatic pick, the
// closer-server check and its notices.

// serverGroup is a candidate's group: its host and port (a profile
// without a host is a group of its own).
func serverGroup(c serverCandidate) string {
	if c.Profile.Host == "" {
		return "id " + c.Profile.ID
	}
	return hostPortKey(c.Profile.Host, c.Profile.Port)
}

// siblings tells whether a and b are two official candidates of one server.
func siblings(cands []serverCandidate, a, b string) bool {
	if a == b {
		return false
	}
	ca, okA := findCandidate(cands, a)
	cb, okB := findCandidate(cands, b)
	return okA && okB && ca.Source != serverSourceAdded && cb.Source != serverSourceAdded && serverGroup(ca) == serverGroup(cb)
}

// guessedRegion is the time zone's region id, "" for none.
func (d *serverDirectory) guessedRegion() string {
	if d.regionGuess == nil {
		return ""
	}
	return d.regionGuess()
}

// serverRows is c's server's official rows in cands (c included when it
// is one of them).
func serverRows(cands []serverCandidate, c serverCandidate) []serverCandidate {
	var rows []serverCandidate
	g := serverGroup(c)
	for _, s := range cands {
		if s.Source != serverSourceAdded && serverGroup(s) == g {
			rows = append(rows, s)
		}
	}
	return rows
}

// preferRegionLocked is the region row of c's server to use for an
// automatic choice: the row of the time zone's region, else the first
// row in that region's NearbyByPreference order, else c. A server without
// region rows, an added server or no guess is c. d.mu is held.
func (d *serverDirectory) preferRegionLocked(cands []serverCandidate, c serverCandidate) serverCandidate {
	if c.Source == serverSourceAdded {
		return c
	}
	guess := d.guessedRegion()
	if guess == "" || c.Profile.Region == guess {
		return c
	}
	rows := serverRows(cands, c)
	if len(rows) < 2 {
		return c
	}
	for _, want := range append([]string{guess}, hostproto.NearbyByPreference(guess)...) {
		for _, r := range rows {
			if r.Profile.Region == want {
				return r
			}
		}
	}
	return c
}

// regionGuessMoveLocked moves an automatic choice (signed in or not) to
// the region row of its server that the time zone gives, once
// (RegionGuessed), with a notice. The account is the same, so LoggedIn
// and the mode stay. A manual choice is never moved. A server without
// region rows leaves RegionGuessed unset: rows shipped later still get
// the move. d.mu is held.
func (d *serverDirectory) regionGuessMoveLocked(cands []serverCandidate) {
	c := d.choice
	if c.RegionGuessed || c.ServerID == "" || (c.Mode != serverModeAuto && c.Mode != "") || flagServer() != "" {
		return
	}
	cand, ok := findCandidate(cands, c.ServerID)
	if !ok || cand.Source == serverSourceAdded || len(serverRows(cands, cand)) < 2 {
		return
	}
	d.choice.RegionGuessed = true
	to := d.preferRegionLocked(cands, cand)
	if to.Profile.ID == cand.Profile.ID {
		if d.hasFile {
			d.saveChoiceLocked()
		}
		return
	}
	d.choice.ServerID = to.Profile.ID
	label := regionLabelOf(to.Profile.Region, to.RegionLabel)
	// No semicolons or colons in notices: some screenpack fonts have none.
	d.notice = fmt.Sprintf("Searching from %s first (your time zone). Change it in the SERVER menu.", label)
	d.noticeID++
	log.Printf("Server list: %s moved to %s (time zone region %s)", cand.Profile.ID, to.Profile.ID, d.guessedRegion())
	d.saveChoiceLocked()
}

// serverGroups counts the distinct servers (host and port) of cands.
func serverGroups(cands []serverCandidate) int {
	seen := map[string]bool{}
	for _, c := range cands {
		seen[serverGroup(c)] = true
	}
	return len(seen)
}

// flagServer is the -nakama-server flag's profile id, or "".
func flagServer() string {
	return strings.TrimSpace(sys.cmdFlags["-nakama-server"])
}

// autoAvailableLocked tells whether an automatic pick can run: a usable
// directory, two official servers or more (added ones do not count, and
// the region rows of one server are one), and no -nakama-server.
func (d *serverDirectory) autoAvailableLocked(cands []serverCandidate) bool {
	return d.dir != nil && !d.disabledLocked() && serverGroups(officialCandidates(cands)) >= 2 && flagServer() == ""
}

func (d *serverDirectory) autoAllowedLocked() bool {
	return d.choice.AutoAllowed != nil && *d.choice.AutoAllowed
}

// resolveLocked applies the choice rules (§2.3 Choice) except the flag:
// the candidate to use, and whether an automatic pick should run first. A
// manual choice whose server is still a candidate; an automatic one that
// signed in (sticky) or is less than serverChoiceKeep old, whose server is
// still a candidate; else a new pick when one is available and allowed;
// else the shipped default.
func (d *serverDirectory) resolveLocked(cands []serverCandidate) (serverCandidate, bool) {
	cand, due := d.resolveDueLocked(cands)
	return cand, due && d.autoAllowedLocked()
}

// resolveDueLocked is resolveLocked, with whether a pick is due whatever
// the player answered (or not yet) about the automatic choice.
func (d *serverDirectory) resolveDueLocked(cands []serverCandidate) (serverCandidate, bool) {
	if room, inUse, ok := d.roomCandidate(); ok && inUse {
		return room, false
	}
	d.regionGuessMoveLocked(cands)
	c := d.choice
	if c.ServerID != "" {
		// An added server is only ever a manual choice.
		if cand, ok := findCandidate(cands, c.ServerID); ok && (c.Mode == serverModeManual || cand.Source != serverSourceAdded) {
			switch {
			case c.Mode == serverModeManual, c.LoggedIn, d.now().Sub(c.PickedAt) < serverChoiceKeep:
				return cand, false
			}
		}
	}
	def := d.shippedDefault()
	cand, ok := findCandidate(cands, def.ID)
	if !ok {
		cand = serverCandidate{Profile: def, RegionLabel: def.RegionLabel, Source: serverSourceShipped}
	}
	// The default's region row that the time zone gives (no directory
	// needed, and the same every time).
	return d.preferRegionLocked(cands, cand), d.autoAvailableLocked(cands)
}

// stickyAutoLocked tells whether the choice in use is an automatic one
// that signed in, on a server still offered: the player has an account
// there and the game never moves them by itself.
func (d *serverDirectory) stickyAutoLocked(cands []serverCandidate) bool {
	c := d.choice
	if c.Mode == serverModeManual || !c.LoggedIn || c.ServerID == "" {
		return false
	}
	cand, ok := findCandidate(cands, c.ServerID)
	return ok && cand.Source != serverSourceAdded
}

// closerAskLocked tells whether the first-run question applies to a player
// who stays on a sticky automatic choice: the game has an automatic choice,
// the player has not allowed it and the closer check has not run. A yes
// runs that check (setAutoAllowed), never a pick.
func (d *serverDirectory) closerAskLocked(cands []serverCandidate) bool {
	return d.choice.CloserCheck != closerCheckDone && !d.autoAllowedLocked() && d.stickyAutoLocked(cands) && d.autoAvailableLocked(cands)
}

// closerCheckDueLocked tells whether the closer check should run now: the
// player allowed the pings and still stays on a sticky automatic choice.
func (d *serverDirectory) closerCheckDueLocked(cands []serverCandidate) bool {
	return d.choice.CloserCheck == closerCheckDue && d.autoAllowedLocked() && d.stickyAutoLocked(cands) && d.autoAvailableLocked(cands)
}

// lookup finds a server by id for -nakama-server and nakama.connect's
// server_id: a candidate (a list entry with its computed scope), else any
// shipped profile.
func (d *serverDirectory) lookup(id string) (NakamaServerProfile, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := findCandidate(d.candidatesLocked(), id); ok {
		return c.Profile, true
	}
	return d.profiles.Find(id)
}

// chosen is the profile nakama.connect() uses: -nakama-server's, else the
// choice (resolveLocked). It never waits for a pick: until one ran, it is
// the shipped default.
func (d *serverDirectory) chosen() (NakamaServerProfile, error) {
	if id := flagServer(); id != "" {
		p, ok := d.lookup(id)
		if !ok {
			return NakamaServerProfile{}, fmt.Errorf("Nakama server profile %q not found", id)
		}
		return p, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c, _ := d.resolveLocked(d.candidatesLocked())
	if c.Profile.ID == "" {
		return NakamaServerProfile{}, fmt.Errorf("Nakama server profile %q not found", "")
	}
	return c.Profile, nil
}

// ---------------------------------------------------------------------------
// Refresh: download and verify the list

// httpClient is a client for the list or the pings: no redirects, the
// directory's network, timeout per request.
func (d *serverDirectory) httpClient(timeout time.Duration, keepAlive bool) *http.Client {
	dial := d.netw.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: timeout}).DialContext
	}
	tr := &http.Transport{
		DialContext:           dial,
		TLSClientConfig:       &tls.Config{RootCAs: d.netw.roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     !keepAlive,
		MaxIdleConnsPerHost:   1,
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errServerListRedirect },
	}
}

// fetchList downloads one list envelope.
func (d *serverDirectory) fetchList(ctx context.Context, client *http.Client, rawURL string) (hostproto.Envelope, error) {
	if !strings.HasPrefix(rawURL, "https://") {
		return hostproto.Envelope{}, fmt.Errorf("%s: not an https URL", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return hostproto.Envelope{}, err
	}
	req.Header.Set("User-Agent", "IKEMEN-GO/"+Version)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return hostproto.Envelope{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return hostproto.Envelope{}, fmt.Errorf("%s: HTTP %d", rawURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, serverListMaxBytes+1))
	if err != nil {
		return hostproto.Envelope{}, err
	}
	if len(body) > serverListMaxBytes {
		return hostproto.Envelope{}, fmt.Errorf("%s: more than %d bytes", rawURL, serverListMaxBytes)
	}
	return hostproto.UnmarshalEnvelope(body)
}

// fetchedList is one downloaded envelope and where it came from.
type fetchedList struct {
	url string
	env hostproto.Envelope
	seq int64
}

// fetchAll downloads urls, serverListParallel at a time; the ones that
// failed are logged and left out.
func (d *serverDirectory) fetchAll(ctx context.Context, urls []string) []fetchedList {
	client := d.httpClient(serverListTimeout, false)
	defer client.CloseIdleConnections()
	sem := make(chan struct{}, serverListParallel)
	out := make([]*fetchedList, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			env, err := d.fetchList(ctx, client, u)
			if err != nil {
				log.Printf("Server list: %v", err)
				return
			}
			f := &fetchedList{url: u, env: env}
			if payload, err := env.PayloadBytes(); err == nil {
				var head struct {
					Seq int64 `json:"seq"`
				}
				if json.Unmarshal(payload, &head) == nil {
					f.seq = head.Seq
				}
			}
			out[i] = f
		}()
	}
	wg.Wait()
	var res []fetchedList
	for _, f := range out {
		if f != nil {
			res = append(res, *f)
		}
	}
	return res
}

// applyFetched runs VerifyList over lists in seq order (a recovery reset,
// which may have a lower seq, is seen before the lists after it), each from
// the state the one before left; the last accepted list wins. Returns
// whether a new list was accepted, and whether any list verified (the
// same list again included). d.mu is held.
func (d *serverDirectory) applyFetchedLocked(lists []fetchedList) (accepted, verified bool) {
	sort.SliceStable(lists, func(i, j int) bool { return lists[i].seq < lists[j].seq })
	for _, f := range lists {
		l, st, err := hostproto.VerifyList(f.env, d.anchors, d.trust, d.now())
		if err != nil {
			log.Printf("Server list from %s refused: %v", f.url, err)
			continue
		}
		verified = true
		if st.PayloadHash == d.trust.PayloadHash && d.list != nil && d.source != "snapshot" {
			// The same list again.
			d.trust = st
			continue
		}
		d.setList(&l, st, f.url)
		accepted = true
		env := f.env
		cache := serverListCache{V: 1, ListID: d.anchors.ListID, FetchedAt: d.now().UTC(), Source: f.url, Envelope: &env, Trust: st}
		if err := d.writeJSON(serverListCachePath, cache); err != nil {
			log.Printf("Server list: cannot save the cache: %v", err)
		}
		if err := d.writeJSON(serverListRevokedPath, serverListRevoked{V: 1, ListID: d.anchors.ListID, Revoked: st.Revoked}); err != nil {
			log.Printf("Server list: cannot save the revoked keys: %v", err)
		}
		log.Printf("Server list: seq %d from %s (%d servers)", l.Seq, f.url, len(l.Servers))
	}
	return accepted, verified
}

// refreshList downloads the list (§2.3 Refresh): directory.urls first,
// then the current list's mirrors, only when the player allowed contacting
// the listed servers. At most once per
// serverListInterval unless force. Returns whether a new list was
// accepted.
func (d *serverDirectory) refreshList(ctx context.Context, force bool) bool {
	d.mu.Lock()
	if d.dir == nil || d.disabledLocked() || (!force && !d.fetched.IsZero() && d.now().Sub(d.fetched) < serverListInterval) {
		d.mu.Unlock()
		return false
	}
	d.fetched = d.now()
	urls := slices.Clone(d.dir.URLs)
	d.mu.Unlock()

	primary := d.fetchAll(ctx, urls)
	d.mu.Lock()
	ok, _ := d.applyFetchedLocked(primary)
	// The mirrors are run by the listed servers' operators: they see the
	// player's IP address, so they are contacted only with the player's yes
	// (as the pings), even when no URL answered; the cached or shipped list
	// stays in use otherwise.
	var mirrors []string
	if d.list != nil && d.autoAllowedLocked() {
		for _, m := range d.list.Mirrors {
			if !slices.Contains(urls, m) {
				mirrors = append(mirrors, m)
			}
		}
	}
	d.mu.Unlock()
	if len(mirrors) == 0 {
		return ok
	}
	more := d.fetchAll(ctx, mirrors)
	d.mu.Lock()
	defer d.mu.Unlock()
	fromMirrors, _ := d.applyFetchedLocked(more)
	return fromMirrors || ok
}

// ---------------------------------------------------------------------------
// Pings and the automatic pick

// pingOne is a server's ping in ms: a warm-up GET of /healthcheck (not
// counted; when it fails the result is -1), then serverPingTimed timed
// GETs on the same connection, the fastest.
func (d *serverDirectory) pingOne(ctx context.Context, p NakamaServerProfile) int {
	client := d.httpClient(serverPingTimeout, true)
	defer client.CloseIdleConnections()
	port := p.Port
	if port == 0 {
		port = 7350
	}
	scheme := "http"
	if p.SSL {
		scheme = "https"
	}
	u := scheme + "://" + net.JoinHostPort(p.Host, strconv.Itoa(port)) + "/healthcheck"
	get := func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return false
		}
		req.Header.Set("User-Agent", "IKEMEN-GO/"+Version)
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	}
	if !get() {
		return -1
	}
	best := -1
	for i := 0; i < serverPingTimed; i++ {
		start := time.Now()
		if !get() {
			continue
		}
		ms := int(time.Since(start).Milliseconds())
		if best < 0 || ms < best {
			best = ms
		}
	}
	return best
}

// pingAll pings cands, serverPingParallel at a time, within
// serverPingDeadline: a server without a result by then counts as -1.
func (d *serverDirectory) pingAll(ctx context.Context, cands []serverCandidate) map[string]int {
	ctx, cancel := context.WithTimeout(ctx, serverPingDeadline)
	defer cancel()
	type result struct {
		id string
		ms int
	}
	// One ping per server: region rows of one host and port get its result.
	byGroup := map[string][]string{}
	var unique []serverCandidate
	for _, c := range cands {
		g := serverGroup(c)
		if len(byGroup[g]) == 0 {
			unique = append(unique, c)
		}
		byGroup[g] = append(byGroup[g], c.Profile.ID)
	}
	all := cands
	cands = unique
	results := make(chan result, len(cands))
	sem := make(chan struct{}, serverPingParallel)
	for _, c := range cands {
		go func() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results <- result{c.Profile.ID, -1}
				return
			}
			defer func() { <-sem }()
			results <- result{c.Profile.ID, d.pingOne(ctx, c.Profile)}
		}()
	}
	out := make(map[string]int, len(all))
	for _, c := range all {
		out[c.Profile.ID] = -1
	}
	groupOf := map[string]string{}
	for _, c := range cands {
		groupOf[c.Profile.ID] = serverGroup(c)
	}
	for range cands {
		select {
		case r := <-results:
			for _, id := range byGroup[groupOf[r.id]] {
				out[id] = r.ms
			}
		case <-ctx.Done():
			return out
		}
	}
	return out
}

// pickLocked chooses the official candidate with the lowest ping ≥ 0
// (an added server is never picked). A tie is
// broken among the tied servers only: the shipped default when it is one
// of them, else the first tied candidate. It saves the choice. When no
// server answered (no network yet, a captive portal), the shipped default
// is used but the choice is saved without PickedAt: it does not count as a
// recent pick, so the next start pings again. d.mu is held.
func (d *serverDirectory) pickLocked(cands []serverCandidate, pings map[string]int) {
	cands = officialCandidates(cands)
	prev := d.choice
	def := d.shippedDefault().ID
	best, bestMs, defTied := "", -1, false
	for _, c := range cands {
		ms, ok := pings[c.Profile.ID]
		if !ok || ms < 0 {
			continue
		}
		switch {
		case bestMs < 0 || ms < bestMs:
			best, bestMs, defTied = c.Profile.ID, ms, c.Profile.ID == def
		case ms == bestMs && c.Profile.ID == def:
			defTied = true
		}
	}
	answered := best != ""
	if !answered || defTied {
		best = def
	}
	// Inside the winning server, a region row: the one in use when it is
	// one of them (the player's region stays), else preferRegionLocked's.
	sibling := siblings(cands, prev.ServerID, best)
	guessed := prev.RegionGuessed
	if sibling {
		best = prev.ServerID
	} else if c, ok := findCandidate(cands, best); ok {
		best = d.preferRegionLocked(cands, c).Profile.ID
		guessed = guessed || (d.guessedRegion() != "" && len(serverRows(cands, c)) >= 2)
	}
	c := serverChoice{V: 1, Mode: serverModeAuto, AutoAllowed: prev.AutoAllowed, ServerID: best, PingsMs: pings, RegionGuessed: guessed}
	if sibling || prev.ServerID == best {
		// The same server: the account is the same.
		c.LoggedIn = prev.LoggedIn
	}
	if answered {
		c.PickedAt = d.now().UTC()
		d.noAnswer = time.Time{}
	} else {
		d.noAnswer = d.now()
	}
	if d.list != nil {
		c.ListSeq = d.list.Seq
	}
	// A server the player added and then removed is not "no longer
	// listed": it never was.
	if prev.ServerID != "" && prev.ServerID != best && prev.LoggedIn && !isAddedServerID(prev.ServerID) && !siblings(cands, prev.ServerID, best) {
		name := d.names[best]
		if cand, ok := findCandidate(cands, best); ok {
			name = cand.Profile.Name
		}
		// No semicolons in notices: some screenpack fonts have none.
		d.notice = fmt.Sprintf("Your server %s is no longer listed. Now using %s. Your account there is new.", d.nameOf(prev.ServerID), name)
		d.noticeID++
	}
	d.choice = c
	d.saveChoiceLocked()
	if answered {
		log.Printf("Server list: picked %s (%d ms)", best, pings[best])
	} else {
		log.Printf("Server list: no server answered, using %s for now", best)
	}
}

func (d *serverDirectory) nameOf(id string) string {
	if n := d.names[id]; n != "" {
		return n
	}
	return id
}

// closerServer is the "closer server" rule: the fastest other official
// candidate that answered, when it is at least serverBetterMs faster than
// current or current did not answer. Another region row of current's
// server is never closer: it is the same server.
func closerServer(cands []serverCandidate, current string, pings map[string]int) (string, bool) {
	cur, ok := pings[current]
	best, bestMs := "", -1
	for _, c := range cands {
		ms, ok := pings[c.Profile.ID]
		if c.Profile.ID == current || !ok || ms < 0 || c.Source == serverSourceAdded || siblings(cands, current, c.Profile.ID) {
			continue
		}
		if bestMs < 0 || ms < bestMs {
			best, bestMs = c.Profile.ID, ms
		}
	}
	if best != "" && (!ok || cur < 0 || bestMs+serverBetterMs <= cur) {
		return best, true
	}
	return "", false
}

// updateBetterLocked counts the refreshes in a row in which another server
// was at least serverBetterMs faster than the automatic choice.
func (d *serverDirectory) updateBetterLocked(cands []serverCandidate, pings map[string]int) {
	if d.choice.Mode == serverModeManual || d.choice.ServerID == "" {
		d.choice.Better.ID, d.choice.Better.Count = "", 0
		return
	}
	if best, ok := closerServer(cands, d.choice.ServerID, pings); ok {
		if d.choice.Better.ID == best {
			d.choice.Better.Count++
		} else {
			d.choice.Better.ID, d.choice.Better.Count = best, 1
		}
	} else {
		d.choice.Better.ID, d.choice.Better.Count = "", 0
	}
}

// closerCheckLocked is the one-time closer check of a player who stays on
// a sticky automatic choice, once pings came back: when another server is
// closer by the closerServer rule, a notice (shown once, by online.lua)
// says so, that their account there would start fresh and where to
// switch. The player is never moved. When no server answered, the check
// stays due. The caller saves the choice. d.mu is held.
func (d *serverDirectory) closerCheckLocked(cands []serverCandidate, pings map[string]int) {
	if !d.closerCheckDueLocked(cands) || !slices.ContainsFunc(officialCandidates(cands), func(c serverCandidate) bool {
		ms, ok := pings[c.Profile.ID]
		return ok && ms >= 0
	}) {
		return
	}
	d.choice.CloserCheck = closerCheckDone
	best, ok := closerServer(cands, d.choice.ServerID, pings)
	if !ok {
		log.Printf("Server list: no server is closer than %s", d.choice.ServerID)
		return
	}
	name := d.nameOf(best)
	if c, ok := findCandidate(cands, best); ok {
		name = c.Profile.Name
	}
	d.notice = fmt.Sprintf("A closer server is available: %s. Your name, rating and friends there would start fresh. You stay on %s unless you switch in the SERVER menu.", name, d.nameOf(d.choice.ServerID))
	d.noticeID++
	log.Printf("Server list: %s is closer than %s (%d ms, %d ms)", best, d.choice.ServerID, pings[best], pings[d.choice.ServerID])
}

// notePingsLocked records pings made while no pick was due: the
// closer-server count, the one-time closer check and the pings saved with
// the choice. d.mu is held.
func (d *serverDirectory) notePingsLocked(cands []serverCandidate, pings map[string]int) {
	d.updateBetterLocked(cands, pings)
	d.closerCheckLocked(cands, pings)
	d.choice.PingsMs = pings
	if d.hasFile {
		d.saveChoiceLocked()
	}
}

// stateLocked is nakama.serverList()'s state: "pinging" while a pick or
// the refresh's pings run, "fetching" while the list downloads, "ready"
// once one of them ended, "idle" before. d.mu is held.
func (d *serverDirectory) stateLocked() string {
	switch {
	case d.picking || d.pinging:
		return "pinging"
	case d.fetching:
		return "fetching"
	case d.ran:
		return "ready"
	}
	return "idle"
}

// refresh is one background run: the list download when fetch (and due,
// or force), then the pings when ping, or when an automatic pick is due;
// pings run only with a directory and once the player allowed them. A due
// pick is made from those pings; otherwise the closer-server count moves
// and a due closer check runs. A due closer check alone does not make the
// start-up refresh ping: its notice would wait in memory until the player
// goes online, and be lost when they quit first. serverReady runs it, just
// before the notice can be shown, or the server menu's pings (whose notes
// show it).
// When a pick already runs (serverReady started it), the refresh leaves
// the pick and its pings to it.
func (d *serverDirectory) refresh(ctx context.Context, fetch, ping, force bool) {
	if fetch {
		d.mu.Lock()
		d.fetching = true
		d.mu.Unlock()
		d.changed()
		d.refreshList(ctx, force)
		d.mu.Lock()
		d.fetching = false
		d.mu.Unlock()
	}
	d.mu.Lock()
	ping = ping || d.wantPing
	d.wantPing = false
	cands := d.candidatesLocked()
	_, needPick := d.resolveLocked(cands)
	ownPick := needPick && !d.picking
	if needPick && !ownPick {
		ping = false
	}
	doPing := (ping || ownPick) && d.dir != nil && d.autoAllowedLocked() && flagServer() == "" && len(cands) > 0
	if doPing {
		d.pinging = !ownPick
		d.picking = d.picking || ownPick
	}
	d.mu.Unlock()
	if doPing {
		d.changed()
		// A pick pings the official servers only, so that servers the
		// player added cannot slow it down; the server menu's pings
		// include them.
		pingCands := cands
		if ownPick {
			pingCands = officialCandidates(cands)
		}
		pings := d.pingAll(ctx, pingCands)
		d.mu.Lock()
		for id, ms := range pings {
			d.pings[id] = ms
		}
		cands = d.candidatesLocked()
		_, needPick = d.resolveLocked(cands)
		switch {
		case needPick && (ownPick || !d.picking):
			d.pickLocked(cands, pings)
		case !needPick:
			d.notePingsLocked(cands, pings)
		}
		d.pinging = false
		if ownPick {
			d.picking = false
		}
		d.mu.Unlock()
	}
	d.mu.Lock()
	d.busy = false
	d.ran = true
	d.mu.Unlock()
	d.changed()
}

// startRefresh runs refresh in the background unless one runs already or
// the game has no directory; delay postpones it (the start-up refresh).
// When one runs already, a request for pings is passed on to it (the
// server menu opened during the start-up refresh). Returns whether it
// started.
func (d *serverDirectory) startRefresh(fetch, ping, force bool, delay time.Duration) bool {
	d.mu.Lock()
	if d.dir == nil || d.busy {
		// Without a directory there is nothing to download or ping.
		d.wantPing = d.wantPing || (ping && d.dir != nil)
		d.mu.Unlock()
		return false
	}
	d.busy = true
	d.mu.Unlock()
	SafeGo(func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		d.refresh(context.Background(), fetch, ping, force)
	})
	return true
}

// startPickLocked starts an automatic pick in the background, unless one
// runs already. It does not wait for a list download that may be running:
// it pings the servers offered now, so it ends within serverPingDeadline.
// d.mu is held.
func (d *serverDirectory) startPickLocked() {
	if d.picking {
		return
	}
	d.picking = true
	SafeGo(func() { d.runPick(context.Background()) })
}

// runPick is startPickLocked's run: the pings, then the pick when one is
// still due, or else the closer check when that was due.
func (d *serverDirectory) runPick(ctx context.Context) {
	d.mu.Lock()
	cands := d.candidatesLocked()
	_, needPick := d.resolveLocked(cands)
	check := !needPick && d.closerCheckDueLocked(cands)
	if check {
		d.checked = true
	}
	d.mu.Unlock()
	if needPick || check {
		d.changed()
		pings := d.pingAll(ctx, officialCandidates(cands))
		d.mu.Lock()
		for id, ms := range pings {
			d.pings[id] = ms
		}
		cands = d.candidatesLocked()
		if _, needPick = d.resolveLocked(cands); needPick {
			d.pickLocked(cands, pings)
		} else {
			d.notePingsLocked(cands, pings)
		}
		d.mu.Unlock()
	}
	d.mu.Lock()
	d.picking = false
	d.ran = true
	d.mu.Unlock()
	d.changed()
}

// ready is nakama.serverReady(): false while an automatic pick, or the
// closer check of a player who stays on a sticky server, runs. When one is
// due (and allowed) it starts it and returns false; it ends within
// serverPingDeadline, also while the list downloads. The closer check is
// started once per run; while a refresh's pings run, they make it.
func (d *serverDirectory) ready() bool {
	if flagServer() != "" {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.picking {
		return false
	}
	cands := d.candidatesLocked()
	if _, needPick := d.resolveLocked(cands); !needPick {
		if d.checked || !d.closerCheckDueLocked(cands) {
			return true
		}
		if d.pinging {
			return false
		}
	} else if !d.noAnswer.IsZero() && d.now().Sub(d.noAnswer) < serverNoAnswerRetry {
		// The last pick had no answer: go on with the shipped default.
		return true
	}
	d.startPickLocked()
	return false
}

// ---------------------------------------------------------------------------
// The player's choices

// selectServer is nakama.selectServer(id): "auto" for the automatic
// choice, else a candidate's id (a manual choice). It is saved.
func (d *serverDirectory) selectServer(id string) error {
	if isRoomServerID(id) {
		if currentRoom.state().id != id || !currentRoom.use(true) {
			return fmt.Errorf("server %q is not offered", id)
		}
		d.changed()
		return nil
	}
	currentRoom.use(false)
	d.mu.Lock()
	cands := d.candidatesLocked()
	if id == serverModeAuto {
		if d.choice.Mode == serverModeManual {
			d.choice.ServerID, d.choice.LoggedIn = "", false
		}
		d.choice.Mode = serverModeAuto
		d.choice.Better.ID, d.choice.Better.Count = "", 0
		d.saveChoiceLocked()
		if _, needPick := d.resolveLocked(cands); needPick {
			d.startPickLocked()
		}
		d.mu.Unlock()
		d.changed()
		return nil
	}
	if _, ok := findCandidate(cands, id); !ok {
		d.mu.Unlock()
		return fmt.Errorf("server %q is not offered", id)
	}
	// Another region row of the same server keeps the account.
	loggedIn := (d.choice.ServerID == id || siblings(cands, d.choice.ServerID, id)) && d.choice.LoggedIn
	d.choice.Mode = serverModeManual
	d.choice.ServerID = id
	d.choice.PickedAt = d.now().UTC()
	d.choice.LoggedIn = loggedIn
	d.choice.Better.ID, d.choice.Better.Count = "", 0
	if d.list != nil {
		d.choice.ListSeq = d.list.Seq
	}
	d.saveChoiceLocked()
	d.mu.Unlock()
	d.changed()
	return nil
}

// setAutoAllowed is nakama.setAutoAllowed: the answer to the first-run
// notice (or the menu's toggle). Turning it off drops an automatic choice
// that never signed in, so the shipped default is used. Turning it on for
// a player who stays on a sticky automatic choice makes the closer check
// due (once): they stay where they are, and hear about a closer server.
func (d *serverDirectory) setAutoAllowed(allowed bool) {
	d.mu.Lock()
	d.choice.AutoAllowed = &allowed
	if !allowed && d.choice.Mode != serverModeManual && !d.choice.LoggedIn {
		d.choice.ServerID = ""
	}
	if allowed && d.choice.CloserCheck == "" && d.stickyAutoLocked(d.candidatesLocked()) {
		d.choice.CloserCheck = closerCheckDue
	}
	d.saveChoiceLocked()
	d.mu.Unlock()
	d.changed()
}

// markLoggedIn records the first successful sign-in on the chosen server
// (cfg is the client's): from then on an automatic choice is sticky. With
// no choice yet, a sign-in on the default makes the default the sticky
// choice. Only games with a directory keep a choice file.
func (d *serverDirectory) markLoggedIn(cfg NakamaConfig) {
	if flagServer() != "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dir == nil && !d.hasFile {
		return
	}
	cand, _ := d.resolveLocked(d.candidatesLocked())
	p := cand.Profile
	if isRoomServerID(p.ID) {
		return
	}
	port := p.Port
	if port == 0 {
		port = 7350
	}
	if !strings.EqualFold(p.Host, cfg.Host) || port != cfg.Port {
		return
	}
	if d.choice.ServerID == p.ID && d.choice.LoggedIn {
		return
	}
	if d.choice.ServerID != p.ID {
		d.choice.ServerID = p.ID
		d.choice.PickedAt = d.now().UTC()
		if d.choice.Mode == "" {
			d.choice.Mode = serverModeAuto
		}
	}
	d.choice.LoggedIn = true
	d.saveChoiceLocked()
}

// ---------------------------------------------------------------------------
// The view the Lua API returns

type serverView struct {
	ID          string
	Name        string
	Region      string
	RegionLabel string
	Operator    string
	PingMs      int
	Source      string
	Selected    bool
	// Official: a shipped profile or a list entry, whose ranking is the
	// game's; not a server the player added.
	Official bool
	// Host and Port: an added server's address (empty for official ones).
	Host string
	Port int
	// SameAccount: another region row of the selected server (the same
	// account and ranking).
	SameAccount bool
	// Room: a friend's room (nakama_room.go).
	Room bool
}

type serverListView struct {
	State         string
	Auto          bool
	AutoAllowed   *bool
	AutoAvailable bool
	PickDue       bool // the first-run question applies: an automatic pick, or a sticky player's closer check, would run once allowed
	Selected      string
	SelectedName  string
	Default       string
	Title         string // the list's title, "" without a list
	Sticky        bool
	Better        string
	BetterName    string
	ListSeq       int64 // 0: no list
	Stale         bool
	Updated       string // the list's issued_at date
	Disabled      bool
	Notice        string
	NoticeID      int
	FlagServer    string // -nakama-server's id, "" without it
	Groups        int    // distinct servers (host and port) of Servers
	Servers       []serverView
}

// view is nakama.serverList()'s data.
func (d *serverDirectory) view() serverListView {
	d.mu.Lock()
	defer d.mu.Unlock()
	cands := d.candidatesLocked()
	sel, due := d.resolveDueLocked(cands)
	if id := flagServer(); id != "" {
		if c, ok := findCandidate(cands, id); ok {
			sel = c
		} else if p, ok := d.profiles.Find(id); ok {
			sel = serverCandidate{Profile: p, Source: serverSourceShipped}
		}
	}
	v := serverListView{
		State:         d.stateLocked(),
		Auto:          flagServer() == "" && d.choice.Mode != serverModeManual && !isRoomServerID(sel.Profile.ID),
		AutoAllowed:   d.choice.AutoAllowed,
		AutoAvailable: d.autoAvailableLocked(cands),
		PickDue:       due || d.closerAskLocked(cands),
		Selected:      sel.Profile.ID,
		SelectedName:  sel.Profile.Name,
		Default:       d.shippedDefault().ID,
		Sticky:        d.choice.ServerID == sel.Profile.ID && d.choice.LoggedIn,
		Disabled:      d.disabledLocked(),
		Notice:        d.notice,
		NoticeID:      d.noticeID,
		FlagServer:    flagServer(),
	}
	if !isRoomServerID(sel.Profile.ID) && d.choice.Better.Count >= serverBetterRuns && d.choice.Better.ID != sel.Profile.ID {
		if c, ok := findCandidate(cands, d.choice.Better.ID); ok {
			v.Better, v.BetterName = c.Profile.ID, c.Profile.Name
		}
	}
	if _, ok := d.listUsableLocked(); ok {
		v.ListSeq = d.list.Seq
		v.Stale = d.now().After(d.list.ExpiresAt)
		v.Updated = d.list.IssuedAt.UTC().Format("2006-01-02")
		v.Title = d.list.Title
	}
	v.Groups = serverGroups(cands)
	// A server's group ping is its first row's, and its rows keep their
	// shipped order (the first row's index sorts the server).
	type rowKey struct{ ping, first, index int }
	keys := map[string]rowKey{}
	groupPing, groupFirst := map[string]int{}, map[string]int{}
	for i, c := range cands {
		g := serverGroup(c)
		if _, ok := groupFirst[g]; !ok {
			ms, ok := d.pings[c.Profile.ID]
			if !ok {
				ms = -1
			}
			groupFirst[g], groupPing[g] = i, ms
		}
	}
	for i, c := range cands {
		ms, ok := d.pings[c.Profile.ID]
		if !ok {
			ms = -1
		}
		g := serverGroup(c)
		keys[c.Profile.ID] = rowKey{groupPing[g], groupFirst[g], i}
		sv := serverView{
			ID: c.Profile.ID, Name: c.Profile.Name, Region: c.Profile.Region,
			RegionLabel: regionLabelOf(c.Profile.Region, c.RegionLabel),
			Operator:    c.Operator, PingMs: ms, Source: c.Source, Selected: c.Profile.ID == sel.Profile.ID,
			Official:    c.Source != serverSourceAdded,
			SameAccount: siblings(cands, sel.Profile.ID, c.Profile.ID),
		}
		sv.Room = isRoomServerID(sv.ID)
		if !sv.Official && !sv.Room {
			sv.Host, sv.Port = c.Profile.Host, c.Profile.Port
		}
		v.Servers = append(v.Servers, sv)
	}
	// The official servers first, by their server's ping (unknown last),
	// a server's region rows together in their shipped order; then the
	// added ones by name.
	sort.SliceStable(v.Servers, func(i, j int) bool {
		x, y := v.Servers[i], v.Servers[j]
		if x.Official != y.Official {
			return x.Official
		}
		if !x.Official {
			return strings.ToLower(x.Name) < strings.ToLower(y.Name)
		}
		kx, ky := keys[x.ID], keys[y.ID]
		a, b := kx.ping, ky.ping
		if (a < 0) != (b < 0) {
			return a >= 0
		}
		if a >= 0 && a != b {
			return a < b
		}
		if kx.first != ky.first {
			return kx.first < ky.first
		}
		return kx.index < ky.index
	})
	return v
}
