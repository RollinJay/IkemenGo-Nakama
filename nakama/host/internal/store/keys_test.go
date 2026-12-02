package store

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// fastScrypt lowers the scrypt cost for tests that are not about the KDF itself.
func fastScrypt(t *testing.T) {
	old := ikkeyScryptN
	ikkeyScryptN = 1 << 14
	t.Cleanup(func() { ikkeyScryptN = old })
}

const testPass = "correct horse battery"

func TestIkkeyRoundTripRealCost(t *testing.T) {
	pub, file, err := NewRecoveryKey(testPass)
	if err != nil {
		t.Fatal(err)
	}
	var f ikkeyFile
	if err := json.Unmarshal(file, &f); err != nil {
		t.Fatal(err)
	}
	if f.V != 1 || f.Kind != KindRecoveryKey || f.KDF != "scrypt" || f.N != 131072 || f.R != 8 || f.P != 1 ||
		f.Public != hostproto.FormatPublicKey(pub) || f.Fingerprint != hostproto.Fingerprint(pub) {
		t.Fatalf("file fields: %+v", f)
	}
	if strings.Contains(string(file), "seed") {
		t.Fatal("plain seed JSON visible in the file")
	}
	u, err := OpenKeyFile(file, testPass)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if !bytes.Equal(u.Pub, pub) || u.Kind != KindRecoveryKey {
		t.Fatal("wrong key opened")
	}
	if _, err := OpenKeyFile(file, testPass+"x"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase = %v", err)
	}
}

func TestIkkeyErrors(t *testing.T) {
	fastScrypt(t)
	if _, _, err := NewRootKey("short pass"); !errors.Is(err, ErrWeakPassphrase) {
		t.Fatalf("weak passphrase = %v", err)
	}
	// Twelve characters, counted as characters rather than bytes.
	if _, _, err := NewRootKey("ÄÖÜäöüßÄÖÜäö"); err != nil {
		t.Fatalf("12 non-ASCII characters refused: %v", err)
	}
	pub, file, err := NewRootKey(testPass)
	if err != nil {
		t.Fatal(err)
	}
	edit := func(f func(m map[string]any)) []byte {
		var m map[string]any
		json.Unmarshal(file, &m)
		f(m)
		b, _ := json.Marshal(m)
		return b
	}
	other, err := hostproto.Sign(hostproto.KindReply, []byte(`{}`), mustKey(t))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		file []byte
	}{
		{"not json", []byte("{")},
		{"version 2", edit(func(m map[string]any) { m["v"] = 2 })},
		{"unknown kind", edit(func(m map[string]any) { m["kind"] = "other" })},
		{"huge n", edit(func(m map[string]any) { m["n"] = 1 << 24 })},
		{"n over 256 MiB of memory", edit(func(m map[string]any) { m["n"] = 1 << 19 })},
		{"n not power of two", edit(func(m map[string]any) { m["n"] = 100000 })},
		{"other kdf", edit(func(m map[string]any) { m["kdf"] = "argon2" })},
		{"public swapped", edit(func(m map[string]any) { m["public"] = other.Sigs[0].Key })},
		{"box damaged", edit(func(m map[string]any) { m["box"] = "AAAA" })},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if u, err := OpenKeyFile(tc.file, testPass); err == nil {
				u.Close()
				t.Fatal("accepted")
			}
		})
	}
	u, err := OpenKeyFile(file, testPass)
	if err != nil || !bytes.Equal(u.Pub, pub) || u.Kind != KindRootKey {
		t.Fatalf("open: %v", err)
	}
	u.Close()
}

func mustKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	k, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestUnlockedCloseZeroes(t *testing.T) {
	fastScrypt(t)
	_, file, err := NewRootKey(testPass)
	if err != nil {
		t.Fatal(err)
	}
	u, err := OpenKeyFile(file, testPass)
	if err != nil {
		t.Fatal(err)
	}
	env, err := u.Sign(hostproto.KindDelegation, []byte(`{"v":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.Verify(hostproto.KindDelegation, []ed25519.PublicKey{u.Pub}); err != nil {
		t.Fatal(err)
	}
	held := u.priv // the same backing array Close must wipe
	u.Close()
	if !bytes.Equal(held, make([]byte, len(held))) {
		t.Fatal("Close did not zero the private key")
	}
	if _, err := u.Sign(hostproto.KindDelegation, nil); !errors.Is(err, ErrKeyClosed) {
		t.Fatalf("Sign after Close = %v", err)
	}
	u.Close() // second Close is harmless
}

func TestCosign(t *testing.T) {
	fastScrypt(t)
	pub := mustKey(t)
	_, rootFile, _ := NewRootKey(testPass)
	_, recFile, _ := NewRecoveryKey(testPass)
	root, _ := OpenKeyFile(rootFile, testPass)
	rec, _ := OpenKeyFile(recFile, testPass)
	defer root.Close()
	defer rec.Close()
	e, err := hostproto.Sign(hostproto.KindServerList, []byte(`{"v":1}`), pub)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := root.Cosign(e)
	if err != nil {
		t.Fatal(err)
	}
	e2, _ = rec.Cosign(e2)
	e2, _ = rec.Cosign(e2) // same key twice: no duplicate
	if len(e.Sigs) != 1 || len(e2.Sigs) != 3 {
		t.Fatalf("sigs: %d %d", len(e.Sigs), len(e2.Sigs))
	}
	for _, k := range []ed25519.PublicKey{pub.Public().(ed25519.PublicKey), root.Pub, rec.Pub} {
		if _, _, err := e2.Verify(hostproto.KindServerList, []ed25519.PublicKey{k}); err != nil {
			t.Fatalf("signature missing: %v", err)
		}
	}
}

func TestCreateAndUnlockRoot(t *testing.T) {
	fastScrypt(t)
	s := openTemp(t)
	if err := os.WriteFile(s.Path("creator", "list.json"), []byte(`{"list_id":"lst_0123456789abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UnlockRoot(testPass, nil); !errors.Is(err, ErrNoLocalRoot) {
		t.Fatalf("UnlockRoot before create = %v", err)
	}
	pub, file, err := s.CreateRootKey(testPass)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(file), `"list_id": "lst_0123456789abcdef"`) {
		t.Fatalf("list_id missing: %s", file)
	}
	if err := privfile.Verify(s.Path("keys", "root.ikkey")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateRootKey(testPass); !errors.Is(err, ErrRootExists) {
		t.Fatalf("second CreateRootKey = %v", err)
	}
	roots, rec, err := s.CreatorPublic()
	if err != nil || len(roots) != 1 || !bytes.Equal(roots[0], pub) || len(rec) != 0 {
		t.Fatalf("CreatorPublic = %v %v %v", roots, rec, err)
	}
	ck, _ := s.LoadCreatorKeys()
	if ck.Fingerprint != hostproto.Fingerprint(pub) {
		t.Fatalf("fingerprint %q", ck.Fingerprint)
	}
	u, err := s.UnlockRoot(testPass, nil)
	if err != nil || !bytes.Equal(u.Pub, pub) {
		t.Fatalf("UnlockRoot: %v", err)
	}
	u.Close()
	if _, err := s.UnlockRoot("wrong passphrase!", nil); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase = %v", err)
	}
	// Keep only the backup: delete the local copy, then unlock from the file.
	if err := s.DeleteLocalRoot(); err != nil || s.HasLocalRoot() {
		t.Fatalf("DeleteLocalRoot: %v", err)
	}
	if _, _, err := s.CreateRootKey(testPass); !errors.Is(err, ErrRootExists) {
		t.Fatalf("CreateRootKey with a root in creator/keys.json = %v", err)
	}
	if u, err = s.UnlockRoot(testPass, file); err != nil {
		t.Fatal(err)
	}
	u.Close()
	_, recFile, _ := NewRecoveryKey(testPass)
	if _, err := s.UnlockRoot(testPass, recFile); err == nil {
		t.Fatal("recovery file accepted as root")
	}
	if err := s.ImportRootKey(recFile); err == nil {
		t.Fatal("recovery file imported as root")
	}
	if err := s.ImportRootKey(file); err != nil || !s.HasLocalRoot() {
		t.Fatalf("ImportRootKey: %v", err)
	}
	// Recovery public key recorded by the caller.
	recPub, _, _ := NewRecoveryKey(testPass)
	ck.Recovery = []string{hostproto.FormatPublicKey(recPub)}
	ck.RecoverySaved = true
	if err := s.SaveCreatorKeys(ck); err != nil {
		t.Fatal(err)
	}
	if _, rec, _ := s.CreatorPublic(); len(rec) != 1 || !bytes.Equal(rec[0], recPub) {
		t.Fatal("recovery key not saved")
	}
	ck.Roots = append(ck.Roots, "ed25519:bad")
	if err := s.SaveCreatorKeys(ck); err == nil {
		t.Fatal("malformed key saved")
	}
}

func delegationFor(t *testing.T, root *Unlocked, pub ed25519.PublicKey) hostproto.Envelope {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	payload, _ := json.Marshal(map[string]any{"v": 1, "list_id": "lst_0123456789abcdef",
		"key": hostproto.FormatPublicKey(pub), "issued_at": now, "expires_at": now.Add(120 * 24 * time.Hour),
		"scope": []string{"list", "invite"}})
	e, err := root.Sign(hostproto.KindDelegation, payload)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPublishingKeyAndDelegation(t *testing.T) {
	fastScrypt(t)
	s := openTemp(t)
	if _, _, err := s.CreateRootKey(testPass); err != nil {
		t.Fatal(err)
	}
	root, err := s.UnlockRoot(testPass, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, _, err := s.PublishingKey(); !errors.Is(err, ErrNoPublishingKey) {
		t.Fatalf("before any key = %v", err)
	}
	p1, err := s.NewPublishingKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PublishingKey(); !errors.Is(err, ErrNoPublishingKey) {
		t.Fatalf("before the delegation = %v", err)
	}
	if err := s.SaveDelegation(delegationFor(t, root, mustKey(t).Public().(ed25519.PublicKey))); !errors.Is(err, ErrDelegationKey) {
		t.Fatalf("delegation for a stranger = %v", err)
	}
	if err := s.SaveDelegation(delegationFor(t, root, p1)); err != nil {
		t.Fatal(err)
	}
	k, d, err := s.PublishingKey()
	if err != nil || !bytes.Equal(k.Public().(ed25519.PublicKey), p1) || d == nil || d.Format != hostproto.KindDelegation {
		t.Fatalf("PublishingKey: %v", err)
	}
	if err := privfile.Verify(s.Path("keys", "publish_ed25519.json")); err != nil {
		t.Fatal(err)
	}
	// Renewal for the same key.
	if err := s.SaveDelegation(delegationFor(t, root, p1)); err != nil {
		t.Fatal(err)
	}
	// A new key waits for its delegation; the old one stays in use.
	p2, _ := s.NewPublishingKey()
	if k, _, _ := s.PublishingKey(); !bytes.Equal(k.Public().(ed25519.PublicKey), p1) {
		t.Fatal("new key used before its delegation")
	}
	if err := s.SaveDelegation(delegationFor(t, root, p2)); err != nil {
		t.Fatal(err)
	}
	if k, _, _ := s.PublishingKey(); !bytes.Equal(k.Public().(ed25519.PublicKey), p2) {
		t.Fatal("new key not promoted")
	}
	if _, err := os.Stat(s.Path("keys", publishNextFile)); !os.IsNotExist(err) {
		t.Fatal("pending key file left")
	}
	// A crash after writing the delegation but before the rename is finished on the next read.
	p3, _ := s.NewPublishingKey()
	d3 := delegationFor(t, root, p3)
	if err := privfile.Write(s.Path("keys", delegationFile), hostproto.MarshalEnvelope(d3)); err != nil {
		t.Fatal(err)
	}
	if k, _, err := s.PublishingKey(); err != nil || !bytes.Equal(k.Public().(ed25519.PublicKey), p3) {
		t.Fatalf("interrupted promotion: %v", err)
	}
	notDelegation, _ := root.Sign(hostproto.KindServerList, []byte(`{"key":"x"}`))
	if err := s.SaveDelegation(notDelegation); err == nil {
		t.Fatal("a list saved as a delegation")
	}
}
