package main

// Servers the player adds (unofficial servers): a tournament's or a LAN's
// own Nakama, or any server that runs this game's modules. The official
// servers are the shipped profiles and the creator's signed list
// (nakama_serverlist.go); their ranking is the game's. An added server
// keeps its own ladder under its own runner's settings, which the game
// labels as such.
//
// The player adds one by its address and server key in the server
// picker; they are kept in save/online_servers_added.json. A tournament
// organiser can also hand players a profiles file (the shape of
// data/online/servers.json) to put in save/online_servers/: its servers
// are read at start and cannot be removed in the game.
//
// An added server never gets the install's device id or anything of an
// official server: the game always signs in there with the id derived for
// its host and port (nakamaDeviceIDFor, scope "server"). An address that is
// one of the official servers' is refused, so the same server is never
// both. Added servers are never picked automatically and never count for
// the automatic choice, the closer-server notice or the notice of a server
// that left the list.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const (
	serverAddedPath = "save/online_servers_added.json"
	// serverImportDir holds profiles files a player was handed; read only.
	serverImportDir = "online_servers"

	serverSourceAdded = "added"
	// serverAddedIDPrefix starts every added server's id; the rest is a
	// hash of its host and port (addedServerID).
	serverAddedIDPrefix = "added-"
	// serverAddedMax is the most added servers, imported ones included.
	serverAddedMax       = 32
	serverAddedNameMax   = 32
	serverAddedKeyMax    = 128
	serverAddedHostMax   = 253
	serverAddedPortPlain = 7350
)

// serverAddedEntry is one server of save/online_servers_added.json.
type serverAddedEntry struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Host      string    `json:"host"`
	Port      int       `json:"port"`
	SSL       bool      `json:"ssl"`
	ServerKey string    `json:"server_key"`
	AddedAt   time.Time `json:"added_at,omitzero"`
}

// serverAddedFile is save/online_servers_added.json.
type serverAddedFile struct {
	V       int                `json:"v"`
	Servers []serverAddedEntry `json:"servers"`
}

// addedServer is an added server in memory: from the file, or imported
// from save/online_servers/<file> (read only).
type addedServer struct {
	serverAddedEntry
	ImportFile string // "" for the player's own
}

// addedServerID is the id of an added server: "added-" and 10 hex digits
// of SHA-256 of its lower-case host:port. Adding the same address again
// finds the same entry.
func addedServerID(host string, port int) string {
	sum := sha256.Sum256([]byte(strings.ToLower(host) + ":" + strconv.Itoa(port)))
	return serverAddedIDPrefix + hex.EncodeToString(sum[:])[:10]
}

// isAddedServerID tells whether id is an added server's.
func isAddedServerID(id string) bool {
	return strings.HasPrefix(id, serverAddedIDPrefix)
}

// validDNSName tells whether s is a host name: letters, digits and inner
// hyphens, labels of 1 to 63 characters, at most serverAddedHostMax in all
// and not all digits (a mistyped IPv4 address). One label is allowed: a
// LAN computer's name.
func validDNSName(s string) bool {
	if s == "" || len(s) > serverAddedHostMax {
		return false
	}
	digitsOnly := true
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= '0' && c <= '9':
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '-':
				digitsOnly = false
			default:
				return false
			}
		}
	}
	return !digitsOnly
}

// validAddedHost checks a host as written in a profile or a saved entry:
// a DNS name, an IPv4 address or an IPv6 address (without brackets). It
// returns the host in lower case.
func validAddedHost(host string) (string, error) {
	if host == "" {
		return "", errors.New("the address is empty")
	}
	if len(host) > serverAddedHostMax {
		return "", fmt.Errorf("the address has more than %d characters", serverAddedHostMax)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" {
			return "", errors.New("an IPv6 address with a zone (%) is not allowed")
		}
		// As when typed: an IPv4 address is written as one, so that it
		// is compared with the official servers' addresses as one.
		if a.Is4In6() {
			return "", fmt.Errorf("%q is an IPv4 address: write it as %s", host, a.Unmap())
		}
		return a.String(), nil
	}
	if !validDNSName(host) {
		return "", fmt.Errorf("%q is not a host name or an IP address", host)
	}
	return strings.ToLower(host), nil
}

// parseServerAddress reads an address as players type it: host or
// host:port, where host is a DNS name, an IPv4 address or an IPv6
// address in brackets ([2001:db8::1]:7350). No scheme, path or user. The
// port is serverAddedPortPlain when left out.
func parseServerAddress(addr string) (string, int, error) {
	addr = strings.TrimSpace(addr)
	switch {
	case addr == "":
		return "", 0, errors.New("type the server's address")
	case strings.Contains(addr, "://"):
		return "", 0, errors.New("type the address without http:// or https://")
	case strings.ContainsAny(addr, "/?#\\"):
		return "", 0, errors.New("the address is a host name or an IP address, without a path")
	case strings.Contains(addr, "@"):
		return "", 0, errors.New("the address has no user name (@)")
	case strings.ContainsAny(addr, " \t\r\n"):
		return "", 0, errors.New("the address has no spaces")
	}
	host, portText := addr, ""
	if strings.HasPrefix(addr, "[") {
		end := strings.IndexByte(addr, ']')
		if end < 0 {
			return "", 0, errors.New("an IPv6 address ends with ]")
		}
		host, portText = addr[1:end], addr[end+1:]
		a, err := netip.ParseAddr(host)
		if err != nil || !a.Is6() || a.Is4In6() || a.Zone() != "" {
			return "", 0, fmt.Errorf("%q is not an IPv6 address", host)
		}
		if portText != "" {
			if !strings.HasPrefix(portText, ":") {
				return "", 0, errors.New("after ] comes :port")
			}
			portText = portText[1:]
			if portText == "" {
				return "", 0, errors.New("the port is missing after :")
			}
		}
	} else {
		switch strings.Count(addr, ":") {
		case 0:
		case 1:
			host, portText, _ = strings.Cut(addr, ":")
			if portText == "" {
				return "", 0, errors.New("the port is missing after :")
			}
		default:
			return "", 0, errors.New("an IPv6 address goes in brackets: [2001:db8::1]:7350")
		}
		if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
			return "", 0, errors.New("an IPv6 address goes in brackets: [2001:db8::1]:7350")
		}
	}
	port := serverAddedPortPlain
	if portText != "" {
		n, err := strconv.Atoi(portText)
		if err != nil || strings.TrimLeft(portText, "0123456789") != "" {
			return "", 0, fmt.Errorf("the port %q is not a number", portText)
		}
		port = n
	}
	if port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("the port is 1 to 65535, not %d", port)
	}
	host, err := validAddedHost(host)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// validAddedKey checks a server key: 1 to serverAddedKeyMax printable
// ASCII characters, no spaces.
func validAddedKey(key string) error {
	if key == "" {
		return errors.New("type the server key (the server's runner gives it)")
	}
	if len(key) > serverAddedKeyMax {
		return fmt.Errorf("the server key has more than %d characters", serverAddedKeyMax)
	}
	for i := 0; i < len(key); i++ {
		if key[i] <= 0x20 || key[i] > 0x7e {
			return errors.New("the server key has letters, digits and symbols only, no spaces")
		}
	}
	return nil
}

// addedName is the name shown for an added server: name trimmed, or the
// host when empty, cut to serverAddedNameMax characters. Characters other
// than printable ASCII (what game fonts draw) are refused.
func addedName(name, host string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = host
		if len(name) > serverAddedNameMax {
			name = name[:serverAddedNameMax]
		}
	}
	if len(name) > serverAddedNameMax {
		return "", fmt.Errorf("the name has more than %d characters", serverAddedNameMax)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] > 0x7e {
			return "", errors.New("the name has letters, digits, spaces and symbols only")
		}
	}
	return name, nil
}

// normalizeAddedEntry checks an entry read from a save file or an
// imported file and fills its id, name and port.
func normalizeAddedEntry(e serverAddedEntry) (serverAddedEntry, error) {
	host := strings.TrimSpace(e.Host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host, err := validAddedHost(host)
	if err != nil {
		return e, err
	}
	if e.Port == 0 {
		e.Port = serverAddedPortPlain
	}
	if e.Port < 1 || e.Port > 65535 {
		return e, fmt.Errorf("port %d", e.Port)
	}
	if err := validAddedKey(e.ServerKey); err != nil {
		return e, err
	}
	name, err := addedName(e.Name, host)
	if err != nil {
		return e, err
	}
	e.Host, e.Name = host, name
	e.ID = addedServerID(host, e.Port)
	return e, nil
}

// loadAdded reads the player's added servers, then the files in
// save/online_servers/ (in name order), at most serverAddedMax in all.
// Entries that do not pass the checks are left out and logged.
func (d *serverDirectory) loadAdded() {
	d.added = nil
	seen := map[string]bool{}
	keep := func(e serverAddedEntry, file string) {
		e, err := normalizeAddedEntry(e)
		switch {
		case err != nil:
			log.Printf("Server list: an added server (%s) is not used: %v", addedSource(file), err)
		case seen[e.ID]:
		case len(d.added) >= serverAddedMax:
			log.Printf("Server list: more than %d added servers, %s left out", serverAddedMax, e.Host)
		default:
			seen[e.ID] = true
			d.added = append(d.added, addedServer{serverAddedEntry: e, ImportFile: file})
			d.names[e.ID] = e.Name
		}
	}
	if data, err := os.ReadFile(d.file(serverAddedPath)); err == nil {
		var f serverAddedFile
		if err := json.Unmarshal(data, &f); err != nil || f.V != 1 {
			log.Printf("Server list: %s is not used: %v (version %d)", serverAddedPath, err, f.V)
		} else {
			for _, e := range f.Servers {
				keep(e, "")
			}
		}
	}
	dir := filepath.Join(d.saveDir, serverImportDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			log.Printf("Server list: %s: %v", addedSource(name), err)
			continue
		}
		var p NakamaServerProfiles
		if err := json.Unmarshal(data, &p); err != nil {
			log.Printf("Server list: %s is not used: %v", addedSource(name), err)
			continue
		}
		// Only the address, key, TLS and name are taken: a device id,
		// username, scope, game or build in the file is ignored.
		for _, s := range p.Servers {
			key := s.ServerKey
			if key == "" {
				key = "defaultkey"
			}
			keep(serverAddedEntry{Name: s.Name, Host: s.Host, Port: s.Port, SSL: s.SSL, ServerKey: key}, name)
		}
	}
}

func addedSource(file string) string {
	if file == "" {
		return serverAddedPath
	}
	return "save/" + serverImportDir + "/" + file
}

// saveAddedLocked writes the player's own added servers (not the imported
// ones). d.mu is held.
func (d *serverDirectory) saveAddedLocked() error {
	f := serverAddedFile{V: 1, Servers: []serverAddedEntry{}}
	for _, a := range d.added {
		if a.ImportFile == "" {
			f.Servers = append(f.Servers, a.serverAddedEntry)
		}
	}
	return d.writeJSON(serverAddedPath, f)
}

// hostPortKey is host:port as compared between servers: the host in lower
// case (an IP address in its usual form, an IPv4 address written as IPv6
// as IPv4), the port 7350 when unset.
func hostPortKey(host string, port int) string {
	if port == 0 {
		port = serverAddedPortPlain
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if a, err := netip.ParseAddr(host); err == nil {
		host = a.Unmap().String()
	}
	return strings.ToLower(host) + ":" + strconv.Itoa(port)
}

// officialAtLocked is the official server at host:port, if any: a shipped
// profile (of any game or build) or an entry of the usable list. d.mu is
// held.
func (d *serverDirectory) officialAtLocked(host string, port int) (NakamaServerProfile, bool) {
	key := hostPortKey(host, port)
	for _, p := range d.profiles.Servers {
		if hostPortKey(p.Host, p.Port) == key {
			return p, true
		}
	}
	if _, ok := d.listUsableLocked(); ok {
		for _, s := range d.list.Servers {
			if hostPortKey(s.Host, s.Port) == key {
				return NakamaServerProfile{ID: s.ID, Name: s.Name, Host: s.Host, Port: s.Port}, true
			}
		}
	}
	return NakamaServerProfile{}, false
}

// addedProfile is an added server's profile: the default's game, build
// and STUN servers, and always the "server" device id scope.
func (d *serverDirectory) addedProfile(a addedServer) NakamaServerProfile {
	def := d.shippedDefault()
	return NakamaServerProfile{
		ID: a.ID, Name: a.Name, Host: a.Host, Port: a.Port, ServerKey: a.ServerKey, SSL: a.SSL,
		Status: true, Game: def.Game, Build: def.Build,
		STUNServers:   slices.Clone(def.STUNServers),
		DeviceIDScope: hostproto.DeviceIDScopeServer,
	}
}

// addServer is nakama.addServer: adds the server at address (host[:port])
// with key, or updates the entry of that address. ssl nil: TLS when the
// port is 443. name "": the host. Returns its id.
func (d *serverDirectory) addServer(name, address string, ssl *bool, key string) (string, error) {
	host, port, err := parseServerAddress(address)
	if err != nil {
		return "", err
	}
	if err := validAddedKey(key); err != nil {
		return "", err
	}
	name, err = addedName(name, host)
	if err != nil {
		return "", err
	}
	useTLS := port == 443
	if ssl != nil {
		useTLS = *ssl
	}
	id := addedServerID(host, port)
	d.mu.Lock()
	if p, ok := d.officialAtLocked(host, port); ok {
		d.mu.Unlock()
		return "", fmt.Errorf("%s is already one of the game's own servers (%s): choose it in the list", hostPortKey(host, port), p.Name)
	}
	index := slices.IndexFunc(d.added, func(a addedServer) bool { return a.ID == id })
	switch {
	case index >= 0 && d.added[index].ImportFile != "":
		d.mu.Unlock()
		return "", fmt.Errorf("this server comes from %s: change that file instead", addedSource(d.added[index].ImportFile))
	case index < 0 && len(d.added) >= serverAddedMax:
		d.mu.Unlock()
		return "", fmt.Errorf("at most %d servers can be added: remove one first", serverAddedMax)
	}
	e := serverAddedEntry{ID: id, Name: name, Host: host, Port: port, SSL: useTLS, ServerKey: key, AddedAt: d.now().UTC()}
	old := slices.Clone(d.added)
	if index >= 0 {
		e.AddedAt = d.added[index].AddedAt
		d.added[index].serverAddedEntry = e
	} else {
		d.added = append(d.added, addedServer{serverAddedEntry: e})
	}
	if err := d.saveAddedLocked(); err != nil {
		d.added = old
		d.mu.Unlock()
		return "", fmt.Errorf("the server could not be saved: %v", err)
	}
	d.names[id] = name
	d.mu.Unlock()
	log.Printf("Server list: added %s (%s)", id, hostPortKey(host, port))
	d.changed()
	return id, nil
}

// removeServer is nakama.removeServer: removes a server the player added.
// Imported ones stay (their file is the player's to delete). When it was
// the chosen server, the choice goes back to the default. Returns the
// removed server's profile.
func (d *serverDirectory) removeServer(id string) (NakamaServerProfile, error) {
	d.mu.Lock()
	index := slices.IndexFunc(d.added, func(a addedServer) bool { return a.ID == id })
	if index < 0 {
		d.mu.Unlock()
		return NakamaServerProfile{}, fmt.Errorf("server %q is not one you added", id)
	}
	a := d.added[index]
	if a.ImportFile != "" {
		d.mu.Unlock()
		return NakamaServerProfile{}, fmt.Errorf("%s comes from %s and cannot be removed in the game: delete that file instead", a.Name, addedSource(a.ImportFile))
	}
	old := slices.Clone(d.added)
	d.added = slices.Delete(d.added, index, index+1)
	if err := d.saveAddedLocked(); err != nil {
		d.added = old
		d.mu.Unlock()
		return NakamaServerProfile{}, fmt.Errorf("the server list could not be saved: %v", err)
	}
	if d.choice.ServerID == id {
		d.choice.Mode = serverModeAuto
		d.choice.ServerID = ""
		d.choice.LoggedIn = false
		d.choice.PickedAt = time.Time{}
		d.choice.Better.ID, d.choice.Better.Count = "", 0
		d.saveChoiceLocked()
	}
	p := d.addedProfile(a)
	d.mu.Unlock()
	log.Printf("Server list: removed %s", id)
	d.changed()
	return p, nil
}

// officialCandidates are the candidates that count for the automatic
// choice: all but the added servers.
func officialCandidates(cands []serverCandidate) []serverCandidate {
	out := make([]serverCandidate, 0, len(cands))
	for _, c := range cands {
		if c.Source != serverSourceAdded {
			out = append(out, c)
		}
	}
	return out
}
