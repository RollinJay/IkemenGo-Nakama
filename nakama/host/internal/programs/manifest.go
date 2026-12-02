// Package programs installs the third-party programs a server needs (Nakama, PostgreSQL,
// Caddy) from the embedded, sha256-pinned downloads manifest, or uses copies already on the
// computer (spec §2.4.4, §3.8).
package programs

import (
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/download"
)

// Program names a managed program.
type Program string

// The managed programs.
const (
	Nakama     Program = "nakama"
	PostgreSQL Program = "postgresql"
	Caddy      Program = "caddy"
)

// All lists the managed programs in install order.
var All = []Program{Nakama, PostgreSQL, Caddy}

// Asset is one downloadable archive, or an alias to another platform's asset (Use).
type Asset struct {
	URL     string        `json:"url,omitempty"`
	SHA256  string        `json:"sha256,omitempty"`
	Size    int64         `json:"size,omitempty"`
	Archive download.Kind `json:"archive,omitempty"`
	Use     string        `json:"use,omitempty"` // "<goos>-<goarch>" whose asset this platform uses
}

// Manifest is downloads.json.
type Manifest struct {
	V        int                     `json:"v"`
	Programs map[Program]ProgramInfo `json:"programs"`
}

// ProgramInfo lists one program's versions.
type ProgramInfo struct {
	Default  string                 `json:"default"`
	License  string                 `json:"license"`
	Home     string                 `json:"home"`
	Versions map[string]VersionInfo `json:"versions"`
}

// VersionInfo holds one version's assets by "<goos>-<goarch>".
type VersionInfo struct {
	Assets map[string]Asset `json:"assets"`
}

//go:embed downloads.json
var embeddedManifest []byte

var embedded = sync.OnceValue(func() Manifest {
	m, err := ParseManifest(embeddedManifest)
	if err != nil {
		panic("programs: embedded downloads.json: " + err.Error())
	}
	return m
})

// Embedded returns the manifest built into the program.
func Embedded() Manifest { return embedded() }

// ParseManifest parses and validates a manifest.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("programs: manifest: %w", err)
	}
	if m.V != 1 {
		return m, fmt.Errorf("programs: manifest version %d not supported", m.V)
	}
	for p, info := range m.Programs {
		if _, ok := info.Versions[info.Default]; !ok {
			return m, fmt.Errorf("programs: %s: default version %q not listed", p, info.Default)
		}
		for v, vi := range info.Versions {
			for plat, a := range vi.Assets {
				if err := a.validate(vi.Assets); err != nil {
					return m, fmt.Errorf("programs: %s %s %s: %w", p, v, plat, err)
				}
			}
			// Every alias must resolve.
			for plat := range vi.Assets {
				if _, err := resolve(vi.Assets, plat); err != nil {
					return m, fmt.Errorf("programs: %s %s: %w", p, v, err)
				}
			}
		}
	}
	return m, nil
}

func (a Asset) validate(all map[string]Asset) error {
	if a.Use != "" {
		if a.URL != "" || a.SHA256 != "" {
			return fmt.Errorf("an alias must not name its own file")
		}
		if _, ok := all[a.Use]; !ok {
			return fmt.Errorf("alias to unknown platform %q", a.Use)
		}
		return nil
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("url must be https")
	}
	if b, err := hex.DecodeString(a.SHA256); err != nil || len(b) != 32 {
		return fmt.Errorf("sha256 must be 64 hex characters")
	}
	if a.Size <= 0 || a.Size > download.MaxDownload {
		return fmt.Errorf("bad size %d", a.Size)
	}
	switch a.Archive {
	case download.TarGz, download.Zip, download.JarTxz:
	default:
		return fmt.Errorf("unknown archive kind %q", a.Archive)
	}
	return nil
}

func resolve(assets map[string]Asset, plat string) (Asset, error) {
	a, ok := assets[plat]
	for hops := 0; ok && a.Use != ""; hops++ {
		if hops == 4 {
			return Asset{}, fmt.Errorf("alias loop at %s", plat)
		}
		a, ok = assets[a.Use]
	}
	if !ok {
		return Asset{}, fmt.Errorf("no download for %s", plat)
	}
	return a, nil
}

// Asset returns the archive for p at version ("" means the default version) on goos/goarch,
// following "use" aliases (windows-arm64 uses the amd64 Nakama and PostgreSQL).
func (m Manifest) Asset(p Program, version, goos, goarch string) (Asset, error) {
	info, ok := m.Programs[p]
	if !ok {
		return Asset{}, fmt.Errorf("programs: unknown program %q", p)
	}
	if version == "" {
		version = info.Default
	}
	vi, ok := info.Versions[version]
	if !ok {
		return Asset{}, fmt.Errorf("programs: %s %s is not in the manifest", p, version)
	}
	a, err := resolve(vi.Assets, goos+"-"+goarch)
	if err != nil {
		return Asset{}, fmt.Errorf("programs: %s %s: %w", p, version, err)
	}
	return a, nil
}

// Default returns p's default version.
func (m Manifest) Default(p Program) string { return m.Programs[p].Default }
