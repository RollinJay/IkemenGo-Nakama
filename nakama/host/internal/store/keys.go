package store

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store/hostproto"
)

var (
	// ErrNoPublishingKey is returned by PublishingKey before a delegation for a publishing key
	// was saved.
	ErrNoPublishingKey = errors.New("store: no publishing key with a delegation yet")
	// ErrDelegationKey is returned by SaveDelegation when the delegation names neither the
	// current nor the new publishing key.
	ErrDelegationKey = errors.New("store: the delegation is for another publishing key")
)

// plainKeyFile is the format of the unencrypted key files (§3.1) and of the JSON inside an
// encrypted .ikkey box.
type plainKeyFile struct {
	V         int       `json:"v"`
	Seed      string    `json:"seed"` // hex, 32 bytes
	CreatedAt time.Time `json:"created_at"`
}

func newKey() (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return priv, nil
}

func marshalPlainKey(priv ed25519.PrivateKey) ([]byte, error) {
	b, err := json.MarshalIndent(plainKeyFile{V: 1, Seed: hex.EncodeToString(priv.Seed()),
		CreatedAt: time.Now().UTC().Truncate(time.Second)}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func parsePlainKey(b []byte) (ed25519.PrivateKey, error) {
	var f plainKeyFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("store: key file: %w", err)
	}
	if f.V != 1 {
		return nil, fmt.Errorf("store: key file version %d not supported", f.V)
	}
	seed, err := hex.DecodeString(f.Seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("store: key file has a malformed seed")
	}
	defer clear(seed)
	return ed25519.NewKeyFromSeed(seed), nil
}

// loadOrCreateKey must run under s.mu.
func (s *Store) loadOrCreateKey(path string) (ed25519.PrivateKey, error) {
	b, err := readPrivate(path)
	if err == nil {
		return parsePlainKey(b)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	priv, err := newKey()
	if err != nil {
		return nil, err
	}
	b, err = marshalPlainKey(priv)
	if err != nil {
		return nil, err
	}
	if err := privfile.Write(path, b); err != nil {
		return nil, err
	}
	return priv, nil
}

// HostKey returns this machine's host key (keys/host_ed25519.json), created on the first call.
func (s *Store) HostKey() (ed25519.PrivateKey, error) {
	var k ed25519.PrivateKey
	err := s.locked(func() (err error) {
		k, err = s.loadOrCreateKey(s.Path("keys", "host_ed25519.json"))
		return err
	})
	return k, err
}

const (
	publishKeyFile    = "publish_ed25519.json"
	publishNextFile   = "publish_ed25519.next.json"
	delegationFile    = "delegation.json"
	maxDelegationSize = 64 << 10
)

// PublishingKey returns the publishing key and its delegation envelope (keys/publish_ed25519.json
// and keys/delegation.json). ErrNoPublishingKey means no delegation was saved yet.
func (s *Store) PublishingKey() (ed25519.PrivateKey, *hostproto.Envelope, error) {
	var (
		priv ed25519.PrivateKey
		env  *hostproto.Envelope
	)
	err := s.locked(func() error {
		db, err := os.ReadFile(s.Path("keys", delegationFile))
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNoPublishingKey
		}
		if err != nil {
			return fmt.Errorf("store: %w", err)
		}
		e, delegated, err := parseDelegation(db)
		if err != nil {
			return err
		}
		// Finish a promotion that SaveDelegation started (delegation written, rename pending).
		if next, err := s.readKey(publishNextFile); err == nil && bytes.Equal(next.Public().(ed25519.PublicKey), delegated) {
			if err := os.Rename(s.Path("keys", publishNextFile), s.Path("keys", publishKeyFile)); err != nil {
				return fmt.Errorf("store: %w", err)
			}
		}
		cur, err := s.readKey(publishKeyFile)
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNoPublishingKey
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(cur.Public().(ed25519.PublicKey), delegated) {
			return fmt.Errorf("%w (keys/%s and keys/%s disagree)", ErrDelegationKey, publishKeyFile, delegationFile)
		}
		priv, env = cur, &e
		return nil
	})
	return priv, env, err
}

func (s *Store) readKey(name string) (ed25519.PrivateKey, error) {
	b, err := readPrivate(s.Path("keys", name))
	if err != nil {
		return nil, err
	}
	return parsePlainKey(b)
}

// NewPublishingKey makes a new publishing key and returns its public key. The current key stays
// in use until SaveDelegation stores a delegation for the new one; calling NewPublishingKey
// again before that replaces the waiting key.
func (s *Store) NewPublishingKey() (ed25519.PublicKey, error) {
	var pub ed25519.PublicKey
	err := s.locked(func() error {
		priv, err := newKey()
		if err != nil {
			return err
		}
		b, err := marshalPlainKey(priv)
		if err != nil {
			return err
		}
		if err := privfile.Write(s.Path("keys", publishNextFile), b); err != nil {
			return err
		}
		pub = priv.Public().(ed25519.PublicKey)
		return nil
	})
	return pub, err
}

// SaveDelegation stores a delegation envelope (keys/delegation.json). When it names the key made
// by NewPublishingKey, that key becomes the publishing key.
func (s *Store) SaveDelegation(env hostproto.Envelope) error {
	b := hostproto.MarshalEnvelope(env)
	_, delegated, err := parseDelegation(b)
	if err != nil {
		return err
	}
	return s.locked(func() error {
		promote := false
		if next, err := s.readKey(publishNextFile); err == nil && bytes.Equal(next.Public().(ed25519.PublicKey), delegated) {
			promote = true
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if !promote {
			cur, err := s.readKey(publishKeyFile)
			if errors.Is(err, fs.ErrNotExist) {
				return ErrDelegationKey
			}
			if err != nil {
				return err
			}
			if !bytes.Equal(cur.Public().(ed25519.PublicKey), delegated) {
				return ErrDelegationKey
			}
		}
		// The delegation is public data, but privfile still gives an atomic replace.
		if err := privfile.Write(s.Path("keys", delegationFile), b); err != nil {
			return err
		}
		if promote {
			if err := os.Rename(s.Path("keys", publishNextFile), s.Path("keys", publishKeyFile)); err != nil {
				return fmt.Errorf("store: %w", err)
			}
		}
		return nil
	})
}

// parseDelegation checks the envelope's kind and returns the publishing key it delegates. The
// signature is checked by the readers (hostproto.VerifyList), not here.
func parseDelegation(b []byte) (hostproto.Envelope, ed25519.PublicKey, error) {
	if len(b) > maxDelegationSize {
		return hostproto.Envelope{}, nil, errors.New("store: delegation too large")
	}
	e, err := hostproto.UnmarshalEnvelope(b)
	if err != nil {
		return e, nil, fmt.Errorf("store: delegation: %w", err)
	}
	if e.Format != hostproto.KindDelegation {
		return e, nil, fmt.Errorf("store: envelope is %q, not a delegation", e.Format)
	}
	payload, err := base64.RawURLEncoding.DecodeString(e.Payload)
	if err != nil {
		return e, nil, errors.New("store: delegation: malformed payload")
	}
	var d struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(payload, &d); err != nil {
		return e, nil, fmt.Errorf("store: delegation: %w", err)
	}
	pub, err := hostproto.ParsePublicKey(d.Key)
	if err != nil {
		return e, nil, fmt.Errorf("store: delegation: %w", err)
	}
	return e, pub, nil
}
