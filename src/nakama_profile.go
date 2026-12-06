package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const defaultNakamaProfilePath = "data/online/servers.json"

type NakamaServerProfile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	ServerKey string `json:"server_key"`
	SSL       bool   `json:"ssl"`
	Status    bool   `json:"status"`
	DeviceID  string `json:"device_id,omitempty"`
	Username  string `json:"username,omitempty"`
	Game      string `json:"game"`
	Build     string `json:"build"`
	Region    string `json:"region,omitempty"`
	// RegionLabel is the region's name, shown in place of the id; without
	// it the region table's (hostproto.Regions) or the id. Older builds
	// ignore it.
	RegionLabel string   `json:"region_label,omitempty"`
	STUNServers []string `json:"stun_servers,omitempty"`
	// DeviceIDScope is which device id the game signs in with on this
	// server: "install" (the default) the install's own id, "server" one
	// derived from it for this server's host and port (nakamaDeviceIDFor),
	// which is useless on any other server.
	DeviceIDScope string `json:"device_id_scope,omitempty"`
}

type NakamaServerProfiles struct {
	Version int                   `json:"version"`
	Default string                `json:"default"`
	Servers []NakamaServerProfile `json:"servers"`
	// Directory is where the game finds its signed server list and the keys
	// it trusts (nakama_serverlist.go). Older builds ignore it.
	Directory *hostproto.Directory `json:"directory,omitempty"`
}

func (p NakamaServerProfile) clientConfig() NakamaConfig {
	port := p.Port
	if port == 0 {
		port = 7350
	}
	serverKey := p.ServerKey
	if serverKey == "" {
		serverKey = "defaultkey"
	}
	return NakamaConfig{
		Host:        p.Host,
		Port:        port,
		ServerKey:   serverKey,
		UseTLS:      p.SSL,
		Status:      p.Status,
		DeviceID:    p.DeviceID,
		Username:    p.Username,
		Game:        p.Game,
		GameBuild:   p.Build,
		Region:      p.Region,
		RegionLabel: p.RegionLabel,
		RequestTTL:  defaultNakamaRequestTTL,
		// Authenticate derives the id from the scope when DeviceID is empty.
		DeviceIDScope: p.DeviceIDScope,
	}
}

func resolveNakamaProfilePath(path string) string {
	if strings.TrimSpace(path) == "" {
		path = defaultNakamaProfilePath
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(sys.baseDir, path)
}

func LoadNakamaServerProfiles(path string) (*NakamaServerProfiles, error) {
	resolved := resolveNakamaProfilePath(path)
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("read Nakama server profiles %q: %w", resolved, err)
	}
	return parseNakamaServerProfiles(resolved, data)
}

// parseNakamaServerProfiles parses the profiles file resolved holds data
// of, with its checks and defaults.
func parseNakamaServerProfiles(resolved string, data []byte) (*NakamaServerProfiles, error) {
	var profiles NakamaServerProfiles
	if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, fmt.Errorf("parse Nakama server profiles %q: %w", resolved, err)
	}
	if profiles.Version == 0 {
		profiles.Version = 1
	}
	if len(profiles.Servers) == 0 {
		return nil, errors.New("Nakama server profiles contain no servers")
	}
	if profiles.Default == "" {
		profiles.Default = profiles.Servers[0].ID
	}
	for i := range profiles.Servers {
		if profiles.Servers[i].ID == "" {
			return nil, fmt.Errorf("Nakama server profile %d has no id", i)
		}
		if strings.TrimSpace(profiles.Servers[i].Host) == "" {
			return nil, fmt.Errorf("Nakama server profile %q has no host", profiles.Servers[i].ID)
		}
	}
	return &profiles, nil
}

func (p *NakamaServerProfiles) Find(id string) (NakamaServerProfile, bool) {
	if p == nil {
		return NakamaServerProfile{}, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		id = p.Default
	}
	for _, server := range p.Servers {
		if server.ID == id {
			return server, true
		}
	}
	return NakamaServerProfile{}, false
}

// nakamaProfilesPath is the client profiles file: -nakama-config, or the
// shipped data/online/servers.json.
func nakamaProfilesPath() string {
	if val, ok := sys.cmdFlags["-nakama-config"]; ok && strings.TrimSpace(val) != "" {
		return val
	}
	return defaultNakamaProfilePath
}

// defaultNakamaClientConfig is the profile nakama.connect() starts from:
// the -nakama-server flag's, else the player's server choice
// (serverDirectory.chosen: a manual choice, the automatic one, or the
// shipped default). A file without a directory gives the shipped profile
// the flag or the default names, as it always did.
func defaultNakamaClientConfig() (NakamaConfig, []string, error) {
	d, err := serverDirectoryFor(nakamaProfilesPath())
	if err != nil {
		return NakamaConfig{}, nil, err
	}
	profile, err := d.chosen()
	if err != nil {
		return NakamaConfig{}, nil, err
	}
	return profile.clientConfig(), append([]string(nil), profile.STUNServers...), nil
}
