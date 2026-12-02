package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func TestSignSums(t *testing.T) {
	dir := t.TempDir()
	sums := filepath.Join(dir, "SHA256SUMS.txt")
	body := strings.Repeat("ab", 32) + "  Ikemen_GO-1.0.0-linux.zip\n"
	os.WriteFile(sums, []byte(body), 0o644)
	args := []string{"-repo", "example/ikemen", "-tag", "v1.0.0", "-commit", strings.Repeat("c", 40), "-sums", sums,
		"-out", filepath.Join(dir, "SHA256SUMS.txt.sig")}

	t.Setenv("IKEMEN_RELEASE_SIGNING_KEY", "")
	if err := run(args); err == nil {
		t.Fatal("signed without a key")
	}
	if err := run(append(args, "-dry-run")); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "SHA256SUMS.txt.sig")); err == nil {
		t.Fatal("the dry run wrote a signature")
	}

	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 1
	t.Setenv("IKEMEN_RELEASE_SIGNING_KEY", hex.EncodeToString(seed))
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt.sig"))
	if err != nil {
		t.Fatal(err)
	}
	env, err := hostproto.UnmarshalEnvelope(b)
	if err != nil {
		t.Fatal(err)
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	rs, err := hostproto.OpenReleaseSums(env, []ed25519.PublicKey{pub})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	if rs.Repo != "example/ikemen" || rs.Tag != "v1.0.0" || rs.SumsSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%+v", rs)
	}
	t.Setenv("IKEMEN_RELEASE_SIGNING_KEY", "short")
	if err := run(args); err == nil {
		t.Fatal("a bad key was accepted")
	}
}
