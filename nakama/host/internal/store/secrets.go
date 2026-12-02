package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

// ServerSecrets are one server's Nakama and database secrets (secrets/<id>.json, 0600). Each
// is 32 random hex characters (16 bytes).
type ServerSecrets struct {
	HTTPKey           string `json:"http_key"`
	SessionKey        string `json:"session_key"`
	RefreshKey        string `json:"refresh_key"`
	ConsolePassword   string `json:"console_password"`
	ConsoleSigningKey string `json:"console_signing_key"`
	MFAKey            string `json:"mfa_key"`
	DBPassword        string `json:"db_password"`
	// DBAdminPassword is the PostgreSQL superuser's (pg.AdminUser) password. Only ikemen-host
	// uses it; it is never in Nakama's configuration.
	DBAdminPassword string `json:"db_admin_password"`
}

// All returns every secret value, for redaction and secret scans.
func (x ServerSecrets) All() []string {
	return []string{x.HTTPKey, x.SessionKey, x.RefreshKey, x.ConsolePassword, x.ConsoleSigningKey, x.MFAKey, x.DBPassword, x.DBAdminPassword}
}

func (x *ServerSecrets) fill() (changed bool) {
	for _, p := range []*string{&x.HTTPKey, &x.SessionKey, &x.RefreshKey, &x.ConsolePassword,
		&x.ConsoleSigningKey, &x.MFAKey, &x.DBPassword, &x.DBAdminPassword} {
		if *p == "" {
			*p = randomHex(16)
			changed = true
		}
	}
	return changed
}

// Secrets returns the server's secrets, generating and saving any that are missing.
func (s *Store) Secrets(id string) (ServerSecrets, error) {
	if err := checkServerID(id); err != nil {
		return ServerSecrets{}, err
	}
	var x ServerSecrets
	err := s.locked(func() error {
		p := s.Path("secrets", id+".json")
		b, err := readPrivate(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		default:
			if err := json.Unmarshal(b, &x); err != nil {
				return fmt.Errorf("store: secrets of %s: %w", id, err)
			}
		}
		if x.fill() {
			return writeJSON(p, x)
		}
		return nil
	})
	return x, err
}

// RelaySecret returns this machine's UDP relay secret (secrets/relay.secret, 64 hex
// characters), generated on the first call.
func (s *Store) RelaySecret() (string, error) {
	var out string
	err := s.locked(func() error {
		p := s.Path("secrets", "relay.secret")
		b, err := readPrivate(p)
		if err == nil {
			out = strings.TrimSpace(string(b))
			if len(out) >= 32 {
				return nil
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		out = randomHex(32)
		return privfile.Write(p, []byte(out+"\n"))
	})
	return out, err
}

var duckDNSTokenRE = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// DuckDNSToken returns the stored DuckDNS token. When none is stored the error wraps
// fs.ErrNotExist.
func (s *Store) DuckDNSToken() (string, error) {
	var out string
	err := s.locked(func() error {
		b, err := readPrivate(s.Path("secrets", "duckdns.token"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("store: no DuckDNS token: %w", err)
			}
			return err
		}
		out = strings.TrimSpace(string(b))
		return nil
	})
	return out, err
}

// SetDuckDNSToken stores the DuckDNS token (secrets/duckdns.token, 0600). An empty token
// deletes it.
func (s *Store) SetDuckDNSToken(token string) error {
	token = strings.TrimSpace(token)
	return s.locked(func() error {
		p := s.Path("secrets", "duckdns.token")
		if token == "" {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("store: %w", err)
			}
			return nil
		}
		if !duckDNSTokenRE.MatchString(token) {
			return errors.New("store: that does not look like a DuckDNS token")
		}
		return privfile.Write(p, []byte(token+"\n"))
	})
}
