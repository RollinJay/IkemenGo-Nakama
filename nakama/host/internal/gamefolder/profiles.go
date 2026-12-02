package gamefolder

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ServersJSONPath is the game's server profiles file, relative to the game folder.
const ServersJSONPath = "data/online/servers.json"

// LocalProfilePath is the local profile WriteLocalProfile writes (never zipped).
const LocalProfilePath = "data/online/servers-local.json"

// WriteServersJSON writes the game's data/online/servers.json (§1.1 step 10(e), §3.6): the
// creator's own profiles (own; the first is the default), every other profile already in the
// file, and the directory d with its snapshot (the latest signed list) and min_seq = the
// snapshot's seq. Regional servers are never written into servers (they reach new builds only
// through the snapshot; old builds would send them the install-wide device id). The snapshot
// must verify against d's keys and name the default profile. The old file is kept as
// servers.json.bak-<date>; backup is "" when there was none.
func WriteServersJSON(dir string, own []hostproto.ClientProfile, d hostproto.Directory) (backup string, err error) {
	if len(own) == 0 {
		return "", errors.New("gamefolder: no profile of the creator's server")
	}
	if d.Snapshot == nil {
		return "", errors.New("gamefolder: the directory needs the latest signed list as its snapshot")
	}
	d.V = 1
	if d.RecoveryKeys == nil {
		d.RecoveryKeys = []string{}
	}
	a, err := d.Anchors()
	if err != nil {
		return "", fmt.Errorf("gamefolder: %w", err)
	}
	a.MinSeq = 0
	l, _, err := hostproto.VerifyList(*d.Snapshot, a, hostproto.TrustState{}, time.Now())
	if err != nil {
		return "", fmt.Errorf("gamefolder: the snapshot does not verify with the directory's keys: %w", err)
	}
	d.MinSeq = l.Seq
	inList := func(id string) bool {
		return slices.ContainsFunc(l.Servers, func(e hostproto.ServerEntry) bool { return e.ID == id })
	}
	if !inList(own[0].ID) {
		return "", fmt.Errorf("gamefolder: the default server %s is not in the signed list", own[0].ID)
	}
	for _, p := range own {
		if !hostproto.ValidServerID(p.ID) {
			return "", fmt.Errorf("gamefolder: profile id %q is not valid", p.ID)
		}
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(abs, filepath.FromSlash(ServersJSONPath))
	f := hostproto.ClientProfilesFile{Version: 1}
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(old, &f); err != nil {
			return "", fmt.Errorf("gamefolder: %s is not valid JSON: %w", ServersJSONPath, err)
		}
	case errors.Is(err, fs.ErrNotExist):
		old = nil
	default:
		return "", fmt.Errorf("gamefolder: %w", err)
	}
	ownIDs := map[string]bool{}
	for _, p := range own {
		ownIDs[p.ID] = true
	}
	servers := slices.Clone(own)
	for i := range servers {
		if servers[i].DeviceIDScope == "" {
			servers[i].DeviceIDScope = hostproto.DeviceIDScopeInstall
		}
		servers[i].Status = true
	}
	for _, p := range f.Servers {
		if !ownIDs[p.ID] {
			servers = append(servers, p)
		}
	}
	f.Version = 1
	f.Default = own[0].ID
	f.Servers = servers
	f.Directory = &d
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", err
	}
	if old != nil {
		backup = path + ".bak-" + time.Now().Format("20060102-150405")
		if err := writeBackup(backup, old, 0o644); err != nil {
			return "", err
		}
	}
	if err := writeAtomic(path, append(b, '\n'), 0o644); err != nil {
		return backup, err
	}
	return backup, nil
}

// WriteLocalProfile writes data/online/servers-local.json for the creator's own copy of the
// game when the router does not loop the public address back (§1.1 step 8, hairpin NAT): the
// same id, game, build and STUN servers, device id scope "install", host 127.0.0.1, port =
// the Nakama API port, no TLS and no directory. The game uses it with -nakama-config;
// PackageZip never includes it.
func WriteLocalProfile(dir string, own hostproto.ClientProfile, apiPort int) (path string, err error) {
	if apiPort < 1 || apiPort > 65535 {
		return "", fmt.Errorf("gamefolder: port %d out of range", apiPort)
	}
	if !hostproto.ValidServerID(own.ID) {
		return "", fmt.Errorf("gamefolder: profile id %q is not valid", own.ID)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	p := own
	p.Host, p.Port, p.SSL, p.Status = "127.0.0.1", apiPort, false, true
	p.DeviceIDScope = hostproto.DeviceIDScopeInstall
	p.DeviceID, p.Username = "", ""
	f := hostproto.ClientProfilesFile{Version: 1, Default: own.ID, Servers: []hostproto.ClientProfile{p}}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", err
	}
	path = filepath.Join(abs, filepath.FromSlash(LocalProfilePath))
	return path, writeAtomic(path, append(b, '\n'), 0o644)
}
