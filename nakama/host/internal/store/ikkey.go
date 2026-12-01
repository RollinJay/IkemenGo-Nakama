package store

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/nacl/secretbox"
	"golang.org/x/crypto/scrypt"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store/hostproto"
)

// Kinds of encrypted key files (.ikkey, §3.10).
const (
	KindRootKey     = "ikemen-root-key"
	KindRecoveryKey = "ikemen-recovery-key"
)

// MinPassphrase is the minimum passphrase length in characters.
const MinPassphrase = 12

var (
	// ErrWrongPassphrase means the passphrase does not open the key file (or the file is damaged).
	ErrWrongPassphrase = errors.New("store: wrong passphrase")
	// ErrWeakPassphrase means the passphrase is shorter than MinPassphrase characters.
	ErrWeakPassphrase = fmt.Errorf("store: the passphrase needs at least %d characters", MinPassphrase)
	// ErrRootExists is returned by CreateRootKey when this machine already has a root key.
	ErrRootExists = errors.New("store: a root key already exists")
	// ErrNoLocalRoot is returned by UnlockRoot when keys/root.ikkey is absent and no file was given.
	ErrNoLocalRoot = errors.New("store: the root key is not kept on this computer; use its backup file")
	// ErrKeyClosed is returned by Unlocked methods after Close.
	ErrKeyClosed = errors.New("store: key already closed")
)

// scrypt parameters written into new files (spec §3.10). A variable so tests can run faster.
var ikkeyScryptN = 1 << 17

const (
	ikkeyScryptR = 8
	ikkeyScryptP = 1
	rootKeyFile  = "root.ikkey"
)

type ikkeyFile struct {
	V           int    `json:"v"`
	Kind        string `json:"kind"`
	ListID      string `json:"list_id,omitempty"`
	KDF         string `json:"kdf"`
	N           int    `json:"n"`
	R           int    `json:"r"`
	P           int    `json:"p"`
	Salt        string `json:"salt"`  // base64 (standard, padded)
	Nonce       string `json:"nonce"` // base64, 24 bytes
	Box         string `json:"box"`   // base64 secretbox(plain key file JSON)
	Public      string `json:"public"`
	Fingerprint string `json:"fingerprint"`
}

func checkPassphrase(p string) error {
	if utf8.RuneCountInString(p) < MinPassphrase {
		return ErrWeakPassphrase
	}
	return nil
}

func deriveKey(pass string, salt []byte, n, r, p int) (*[32]byte, error) {
	k, err := scrypt.Key([]byte(pass), salt, n, r, p, 32)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	var key [32]byte
	copy(key[:], k)
	clear(k)
	return &key, nil
}

// sealKey encrypts priv into an .ikkey file.
func sealKey(priv ed25519.PrivateKey, kind, listID, pass string) ([]byte, error) {
	if err := checkPassphrase(pass); err != nil {
		return nil, err
	}
	plain, err := marshalPlainKey(priv)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	salt := make([]byte, 16)
	var nonce [24]byte
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key, err := deriveKey(pass, salt, ikkeyScryptN, ikkeyScryptR, ikkeyScryptP)
	if err != nil {
		return nil, err
	}
	defer clear(key[:])
	box := secretbox.Seal(nil, plain, &nonce, key)
	pub := priv.Public().(ed25519.PublicKey)
	b, err := json.MarshalIndent(ikkeyFile{
		V: 1, Kind: kind, ListID: listID, KDF: "scrypt",
		N: ikkeyScryptN, R: ikkeyScryptR, P: ikkeyScryptP,
		Salt:        base64.StdEncoding.EncodeToString(salt),
		Nonce:       base64.StdEncoding.EncodeToString(nonce[:]),
		Box:         base64.StdEncoding.EncodeToString(box),
		Public:      hostproto.FormatPublicKey(pub),
		Fingerprint: hostproto.Fingerprint(pub),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// parseKeyFile checks an .ikkey file's structure and limits without the passphrase.
func parseKeyFile(file []byte) (ikkeyFile, ed25519.PublicKey, error) {
	var f ikkeyFile
	if len(file) > 16<<10 {
		return f, nil, errors.New("store: key file too large")
	}
	if err := json.Unmarshal(file, &f); err != nil {
		return f, nil, fmt.Errorf("store: not a key file: %w", err)
	}
	if f.V != 1 {
		return f, nil, fmt.Errorf("store: key file version %d not supported", f.V)
	}
	if f.Kind != KindRootKey && f.Kind != KindRecoveryKey {
		return f, nil, fmt.Errorf("store: unknown key file kind %q", f.Kind)
	}
	// Bound the work and memory an untrusted file can ask for (N*r*128 bytes, at most 256 MiB,
	// twice what the files this app writes need), so a crafted upload cannot exhaust a small host.
	if f.KDF != "scrypt" || f.N < 1<<14 || f.N > 1<<18 || f.N&(f.N-1) != 0 ||
		f.R < 1 || f.R > 8 || f.P < 1 || f.P > 4 {
		return f, nil, errors.New("store: unsupported key file parameters")
	}
	pub, err := hostproto.ParsePublicKey(f.Public)
	if err != nil {
		return f, nil, fmt.Errorf("store: key file: %w", err)
	}
	return f, pub, nil
}

func openKeyFile(file []byte, pass string) (*Unlocked, error) {
	f, pub, err := parseKeyFile(file)
	if err != nil {
		return nil, err
	}
	salt, err1 := base64.StdEncoding.DecodeString(f.Salt)
	nonceB, err2 := base64.StdEncoding.DecodeString(f.Nonce)
	box, err3 := base64.StdEncoding.DecodeString(f.Box)
	if err1 != nil || err2 != nil || err3 != nil || len(nonceB) != 24 || len(salt) < 8 {
		return nil, errors.New("store: key file is damaged")
	}
	var nonce [24]byte
	copy(nonce[:], nonceB)
	key, err := deriveKey(pass, salt, f.N, f.R, f.P)
	if err != nil {
		return nil, err
	}
	defer clear(key[:])
	plain, ok := secretbox.Open(nil, box, &nonce, key)
	if !ok {
		return nil, ErrWrongPassphrase
	}
	defer clear(plain)
	priv, err := parsePlainKey(plain)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		clear(priv)
		return nil, errors.New("store: key file is damaged (public key does not match)")
	}
	return &Unlocked{Pub: pub, Kind: f.Kind, priv: priv}, nil
}

// Unlocked holds a decrypted root or recovery key in memory until Close, which zeroes it.
type Unlocked struct {
	Pub  ed25519.PublicKey
	Kind string // KindRootKey or KindRecoveryKey

	mu   sync.Mutex
	priv ed25519.PrivateKey
}

// Sign signs payload under kind with this key alone.
func (u *Unlocked) Sign(kind hostproto.Kind, payload []byte) (hostproto.Envelope, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.priv == nil {
		return hostproto.Envelope{}, ErrKeyClosed
	}
	return hostproto.Sign(kind, payload, u.priv)
}

// Cosign adds this key's signature to e (at most 4 signatures in all), for lists signed by
// several keys at once. A signature by the same key already in e is left as it is.
func (u *Unlocked) Cosign(e hostproto.Envelope) (hostproto.Envelope, error) {
	pub := hostproto.FormatPublicKey(u.Pub)
	for _, s := range e.Sigs {
		if s.Key == pub {
			return e, nil
		}
	}
	if len(e.Sigs) >= 4 {
		return e, errors.New("store: an envelope holds at most 4 signatures")
	}
	payload, err := base64.RawURLEncoding.DecodeString(e.Payload)
	if err != nil {
		return e, errors.New("store: malformed payload")
	}
	one, err := u.Sign(e.Format, payload)
	if err != nil {
		return e, err
	}
	e.Sigs = append(slices.Clone(e.Sigs), one.Sigs...)
	return e, nil
}

// Close zeroes the private key. Further Sign calls fail with ErrKeyClosed.
func (u *Unlocked) Close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	clear(u.priv)
	u.priv = nil
}

// NewRootKey makes a root key encrypted with passphrase and returns its public key and .ikkey
// file. It writes nothing; CreateRootKey is the usual first-time call.
func NewRootKey(passphrase string) (pub ed25519.PublicKey, ikkey []byte, err error) {
	return newSealedKey(KindRootKey, "", passphrase)
}

// NewRecoveryKey makes a recovery key encrypted with passphrase. It writes nothing: the file is
// for the creator to save somewhere other than this computer.
func NewRecoveryKey(passphrase string) (pub ed25519.PublicKey, ikkey []byte, err error) {
	return newSealedKey(KindRecoveryKey, "", passphrase)
}

func newSealedKey(kind, listID, pass string) (ed25519.PublicKey, []byte, error) {
	if err := checkPassphrase(pass); err != nil {
		return nil, nil, err
	}
	priv, err := newKey()
	if err != nil {
		return nil, nil, err
	}
	defer clear(priv)
	file, err := sealKey(priv, kind, listID, pass)
	if err != nil {
		return nil, nil, err
	}
	return priv.Public().(ed25519.PublicKey), file, nil
}

// OpenKeyFile decrypts a root or recovery .ikkey file.
func OpenKeyFile(file []byte, passphrase string) (*Unlocked, error) {
	return openKeyFile(file, passphrase)
}

// CreateRootKey makes this creator's first root key, writes it to keys/root.ikkey and records
// its public key in creator/keys.json. It refuses when a root key already exists (on disk or in
// creator/keys.json); further roots are made with NewRootKey and recorded with SaveCreatorKeys.
func (s *Store) CreateRootKey(passphrase string) (pub ed25519.PublicKey, ikkey []byte, err error) {
	if err := checkPassphrase(passphrase); err != nil {
		return nil, nil, err
	}
	err = s.locked(func() error {
		if _, err := os.Lstat(s.Path("keys", rootKeyFile)); err == nil {
			return ErrRootExists
		}
		ck, err := s.loadCreatorKeys()
		if err != nil {
			return err
		}
		if len(ck.Roots) > 0 {
			return ErrRootExists
		}
		pub, ikkey, err = newSealedKey(KindRootKey, s.listID(), passphrase)
		if err != nil {
			return err
		}
		if err := privfile.Write(s.Path("keys", rootKeyFile), ikkey); err != nil {
			return err
		}
		ck.Roots = []string{hostproto.FormatPublicKey(pub)}
		return s.saveCreatorKeys(ck)
	})
	if err != nil {
		return nil, nil, err
	}
	return pub, ikkey, nil
}

// UnlockRoot decrypts the root key from file, or from keys/root.ikkey when file is nil.
func (s *Store) UnlockRoot(passphrase string, file []byte) (*Unlocked, error) {
	if file == nil {
		err := s.locked(func() error {
			b, err := readPrivate(s.Path("keys", rootKeyFile))
			if errors.Is(err, fs.ErrNotExist) {
				return ErrNoLocalRoot
			}
			file = b
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	f, _, err := parseKeyFile(file)
	if err != nil {
		return nil, err
	}
	if f.Kind != KindRootKey {
		return nil, errors.New("store: that file holds a recovery key, not a root key")
	}
	return openKeyFile(file, passphrase)
}

// ImportRootKey checks file's structure and stores it as keys/root.ikkey, replacing any local
// root key file. It does not change creator/keys.json.
func (s *Store) ImportRootKey(file []byte) error {
	f, _, err := parseKeyFile(file)
	if err != nil {
		return err
	}
	if f.Kind != KindRootKey {
		return errors.New("store: that file holds a recovery key, not a root key")
	}
	return s.locked(func() error { return privfile.Write(s.Path("keys", rootKeyFile), file) })
}

// DeleteLocalRoot removes keys/root.ikkey ("don't keep the root key on this computer").
func (s *Store) DeleteLocalRoot() error {
	return s.locked(func() error {
		if err := os.Remove(s.Path("keys", rootKeyFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: %w", err)
		}
		return nil
	})
}

// HasLocalRoot reports whether keys/root.ikkey exists.
func (s *Store) HasLocalRoot() bool {
	_, err := os.Lstat(s.Path("keys", rootKeyFile))
	return err == nil
}

// CreatorKeys is creator/keys.json: the creator's public keys only.
type CreatorKeys struct {
	V             int      `json:"v"`
	Roots         []string `json:"roots"`          // root public keys; the first is the one people confirm
	Recovery      []string `json:"recovery"`       // recovery public keys
	Fingerprint   string   `json:"fingerprint"`    // Fingerprint(first root), filled in on save
	RecoverySaved bool     `json:"recovery_saved"` // the creator ticked "I saved the recovery file"
}

// LoadCreatorKeys reads creator/keys.json (empty when missing).
func (s *Store) LoadCreatorKeys() (CreatorKeys, error) {
	var ck CreatorKeys
	err := s.locked(func() (err error) {
		ck, err = s.loadCreatorKeys()
		return err
	})
	return ck, err
}

// SaveCreatorKeys writes creator/keys.json after checking every key parses.
func (s *Store) SaveCreatorKeys(ck CreatorKeys) error {
	return s.locked(func() error { return s.saveCreatorKeys(ck) })
}

// CreatorPublic returns the creator's root and recovery public keys from creator/keys.json.
func (s *Store) CreatorPublic() (roots, recovery []ed25519.PublicKey, err error) {
	ck, err := s.LoadCreatorKeys()
	if err != nil {
		return nil, nil, err
	}
	if roots, err = parseKeys(ck.Roots); err != nil {
		return nil, nil, err
	}
	if recovery, err = parseKeys(ck.Recovery); err != nil {
		return nil, nil, err
	}
	return roots, recovery, nil
}

func parseKeys(in []string) ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	for _, k := range in {
		pub, err := hostproto.ParsePublicKey(k)
		if err != nil {
			return nil, fmt.Errorf("store: creator/keys.json: %w", err)
		}
		out = append(out, pub)
	}
	return out, nil
}

func (s *Store) loadCreatorKeys() (CreatorKeys, error) {
	ck := CreatorKeys{V: 1}
	b, err := os.ReadFile(s.Path("creator", "keys.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return ck, nil
	}
	if err != nil {
		return ck, fmt.Errorf("store: %w", err)
	}
	if err := json.Unmarshal(b, &ck); err != nil {
		return CreatorKeys{V: 1}, fmt.Errorf("store: creator/keys.json: %w", err)
	}
	return ck, nil
}

func (s *Store) saveCreatorKeys(ck CreatorKeys) error {
	ck.V = 1
	roots, err := parseKeys(ck.Roots)
	if err != nil {
		return err
	}
	if _, err := parseKeys(ck.Recovery); err != nil {
		return err
	}
	ck.Fingerprint = ""
	if len(roots) > 0 {
		ck.Fingerprint = hostproto.Fingerprint(roots[0])
	}
	return writeJSON(s.Path("creator", "keys.json"), ck)
}

// listID returns creator/list.json's list_id, or "" before the creator's list exists.
func (s *Store) listID() string {
	b, err := os.ReadFile(s.Path("creator", "list.json"))
	if err != nil {
		return ""
	}
	var l struct {
		ListID string `json:"list_id"`
	}
	if json.Unmarshal(b, &l) != nil {
		return ""
	}
	return l.ListID
}
