package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const (
	testRepo   = "example/IkemenGo-Example"
	testTag    = "v1.2.3"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
)

// testSeed is a fixed test seed (never a real release key).
var testSeed = bytes.Repeat([]byte{0x42}, ed25519.SeedSize)

// release writes a modules bundle and a SHA256SUMS.txt listing it and another file, as the
// release job has them, and returns the folder, the bundle name and the modules digest.
func release(t *testing.T) (dir, bundle, digest string) {
	t.Helper()
	mods := t.TempDir()
	for name, body := range map[string]string{"main.lua": "-- main\n", "ikemen_a.lua": "return 1\n"} {
		if err := os.WriteFile(filepath.Join(mods, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir = t.TempDir()
	hexSum, digest, err := publicinfo.BuildModulesBundle(mods, dir)
	if err != nil {
		t.Fatal(err)
	}
	bundle = "Ikemen_GO-" + testTag + "-nakama-modules.tar.gz"
	if err := os.Rename(filepath.Join(dir, hexSum+".tar.gz"), filepath.Join(dir, bundle)); err != nil {
		t.Fatal(err)
	}
	other := []byte("a game zip")
	if err := os.WriteFile(filepath.Join(dir, "Ikemen_GO-"+testTag+"-linux.zip"), other, 0o644); err != nil {
		t.Fatal(err)
	}
	otherSum := sha256.Sum256(other)
	sums := fmt.Sprintf("%s  %s\n%s  %s\n", hexSum, bundle, hex.EncodeToString(otherSum[:]), "Ikemen_GO-"+testTag+"-linux.zip")
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS.txt"), []byte(sums), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, bundle, digest
}

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func signArgs(dir, bundle string, extra ...string) []string {
	return append([]string{"-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-repo", testRepo, "-tag", testTag,
		"-commit", testCommit, "-bundle", filepath.Join(dir, bundle)}, extra...)
}

func TestSignAndVerify(t *testing.T) {
	dir, bundle, digest := release(t)
	seedHex := hex.EncodeToString(testSeed)
	var stdout, stderr bytes.Buffer
	if code := run(signArgs(dir, bundle), env(map[string]string{KeyEnv: seedHex}), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), seedHex) {
		t.Fatal("the key was printed")
	}
	sig, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt.sig"))
	if err != nil {
		t.Fatal(err)
	}
	sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt"))
	pub := ed25519.NewKeyFromSeed(testSeed).Public().(ed25519.PublicKey)
	rs, err := forkrel.VerifySums([]ed25519.PublicKey{pub}, testRepo, testTag, sums, sig)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Repo != testRepo || rs.Tag != testTag || rs.Commit != testCommit || rs.ModulesDigest != digest {
		t.Fatalf("signed %+v", rs)
	}
	if !strings.Contains(stdout.String(), hostproto.FormatPublicKey(pub)) {
		t.Fatalf("the public key is not reported: %s", stdout.String())
	}

	// -verify accepts it, and refuses another key, another tag and changed sums.
	stdout.Reset()
	verify := []string{"-verify", "-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-pub", hostproto.FormatPublicKey(pub),
		"-repo", testRepo, "-tag", testTag, "-commit", testCommit}
	if code := run(verify, env(nil), &stdout, &stderr); code != 0 || !strings.HasPrefix(stdout.String(), "OK:") {
		t.Fatalf("verify: exit %d, %s %s", code, stdout.String(), stderr.String())
	}
	otherPub := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32)).Public().(ed25519.PublicKey)
	bad := append([]string(nil), verify...)
	bad[4] = hostproto.FormatPublicKey(otherPub)
	if code := run(bad, env(nil), &stdout, &stderr); code != 1 {
		t.Fatalf("verify with another key: exit %d", code)
	}
	bad = append(append([]string(nil), verify...), "-tag", "v9.9.9")
	if code := run(bad, env(nil), &stdout, &stderr); code != 1 {
		t.Fatalf("verify with another tag: exit %d", code)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS.txt"), append(sums, []byte(strings.Repeat("0", 64)+"  extra.zip\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run(verify, env(nil), &stdout, &stderr); code != 1 {
		t.Fatalf("verify of changed sums: exit %d", code)
	}
}

func TestModulesFolderAndNoDigest(t *testing.T) {
	dir, bundle, _ := release(t)
	key := hex.EncodeToString(testSeed)
	var stdout, stderr bytes.Buffer
	args := []string{"-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-repo", testRepo, "-tag", "nightly", "-commit", testCommit}
	if code := run(args, env(map[string]string{KeyEnv: key}), &stdout, &stderr); code != 0 {
		t.Fatalf("no digest: exit %d: %s", code, stderr.String())
	}
	sig, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt.sig"))
	sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt"))
	rs, err := forkrel.VerifySums([]ed25519.PublicKey{ed25519.NewKeyFromSeed(testSeed).Public().(ed25519.PublicKey)}, testRepo, "nightly", sums, sig)
	if err != nil || rs.ModulesDigest != "" || rs.Tag != "nightly" {
		t.Fatalf("%+v %v", rs, err)
	}
	_ = bundle

	mods := filepath.Join("..", "..", "..", "modules")
	want, err := hostproto.ModulesDigest(os.DirFS(mods))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "other.sig")
	args = append(args, "-modules", mods, "-out", out)
	if code := run(args, env(map[string]string{KeyEnv: key}), &stdout, &stderr); code != 0 {
		t.Fatalf("-modules: exit %d: %s", code, stderr.String())
	}
	sig, _ = os.ReadFile(out)
	rs, err = forkrel.VerifySums([]ed25519.PublicKey{ed25519.NewKeyFromSeed(testSeed).Public().(ed25519.PublicKey)}, testRepo, "nightly", sums, sig)
	if err != nil || rs.ModulesDigest != want {
		t.Fatalf("%+v %v", rs, err)
	}
}

func TestDryRun(t *testing.T) {
	dir, bundle, digest := release(t)
	var stdout, stderr bytes.Buffer
	code := run(signArgs(dir, bundle), env(map[string]string{"GITHUB_ACTIONS": "true"}), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "SHA256SUMS.txt.sig")); !os.IsNotExist(err) {
		t.Fatalf("a dry run wrote the signature: %v", err)
	}
	out := stdout.String()
	if !strings.Contains(out, "Dry run") || !strings.Contains(out, "::warning") || !strings.Contains(out, digest) {
		t.Fatalf("output: %s", out)
	}

	// -dry-run with a key set writes nothing either.
	stdout.Reset()
	code = run(signArgs(dir, bundle, "-dry-run"), env(map[string]string{KeyEnv: hex.EncodeToString(testSeed)}), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "Dry run (-dry-run)") {
		t.Fatalf("exit %d: %s", code, stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "SHA256SUMS.txt.sig")); !os.IsNotExist(err) {
		t.Fatal("-dry-run wrote the signature")
	}

	// -require refuses to dry-run.
	stderr.Reset()
	if code := run(signArgs(dir, bundle, "-require"), env(nil), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), KeyEnv) {
		t.Fatalf("-require without a key: exit %d, %s", code, stderr.String())
	}
}

func TestRefusals(t *testing.T) {
	dir, bundle, _ := release(t)
	key := map[string]string{KeyEnv: hex.EncodeToString(testSeed)}
	var stdout, stderr bytes.Buffer

	// Missing arguments are usage errors.
	if code := run([]string{"-sums", filepath.Join(dir, "SHA256SUMS.txt")}, env(key), &stdout, &stderr); code != 2 {
		t.Fatalf("missing args: exit %d", code)
	}
	if code := run(signArgs(dir, bundle, "-modules", dir), env(key), &stdout, &stderr); code != 2 {
		t.Fatalf("-bundle and -modules: exit %d", code)
	}
	// A bad tag or commit is refused by forkrel.SignSums.
	args := signArgs(dir, bundle)
	args[7] = "not-a-commit"
	if code := run(args, env(key), &stdout, &stderr); code != 1 {
		t.Fatalf("bad commit: exit %d", code)
	}
	// A bundle that is not in the sums, or differs from its line, is refused.
	extra := filepath.Join(dir, "Ikemen_GO-other-nakama-modules.tar.gz")
	data, _ := os.ReadFile(filepath.Join(dir, bundle))
	if err := os.WriteFile(extra, data, 0o644); err != nil {
		t.Fatal(err)
	}
	args = signArgs(dir, bundle)
	args[len(args)-1] = extra
	stderr.Reset()
	if code := run(args, env(key), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not listed") {
		t.Fatalf("unlisted bundle: exit %d, %s", code, stderr.String())
	}
	if err := os.WriteFile(filepath.Join(dir, bundle), append(data, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(signArgs(dir, bundle), env(key), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "does not match") {
		t.Fatalf("changed bundle: exit %d, %s", code, stderr.String())
	}
	// Malformed sums are refused.
	bad := filepath.Join(dir, "bad.txt")
	os.WriteFile(bad, []byte("not a sums file\n"), 0o644)
	if code := run([]string{"-sums", bad, "-repo", testRepo, "-tag", testTag, "-commit", testCommit}, env(key), &stdout, &stderr); code != 1 {
		t.Fatalf("bad sums: exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "SHA256SUMS.txt.sig")); !os.IsNotExist(err) {
		t.Fatal("a refused run wrote a signature")
	}
}

func TestParseKey(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(testSeed)
	for name, s := range map[string]string{
		"hex seed":         hex.EncodeToString(testSeed),
		"hex seed + space": "  " + hex.EncodeToString(testSeed) + "\n",
		"hex private key":  hex.EncodeToString(priv),
		"base64 seed":      base64.StdEncoding.EncodeToString(testSeed),
		"raw url seed":     base64.RawURLEncoding.EncodeToString(testSeed),
		"base64 private":   base64.StdEncoding.EncodeToString(priv),
	} {
		k, err := parseKey(s)
		if err != nil || !k.Equal(priv) {
			t.Errorf("%s: %v", name, err)
		}
	}
	wrongPub := append(append([]byte(nil), testSeed...), bytes.Repeat([]byte{1}, 32)...)
	for name, s := range map[string]string{
		"empty":       "",
		"short":       hex.EncodeToString(testSeed[:31]),
		"not encoded": "this is not a key!",
		"wrong half":  hex.EncodeToString(wrongPub),
	} {
		_, err := parseKey(s)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("%s: the error repeats the value", name)
		}
	}
}

func TestGenKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.key")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-genkey", path}, env(nil), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout.String(), strings.TrimSpace(string(data))) {
		t.Fatal("the new seed was printed")
	}
	k, err := parseKey(string(data))
	if err != nil {
		t.Fatal(err)
	}
	pub := k.Public().(ed25519.PublicKey)
	if !strings.Contains(stdout.String(), hostproto.FormatPublicKey(pub)) || !strings.Contains(stdout.String(), hostproto.Fingerprint(pub)) {
		t.Fatalf("output: %s", stdout.String())
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode().Perm())
		}
	}
	if code := run([]string{"-genkey", path}, env(nil), &stdout, &stderr); code != 1 {
		t.Fatalf("an existing key file was replaced: exit %d", code)
	}
	again, _ := os.ReadFile(path)
	if !bytes.Equal(again, data) {
		t.Fatal("the key file changed")
	}
}

// The release job skips signing a tag that forkrel would refuse (a long branch-release name)
// instead of failing the game's release. Its check must be forkrel's tag rule: a tag it lets
// through is signed (64 characters), one it stops is refused here too (65).
func TestWorkflowTagRule(t *testing.T) {
	const rule = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`
	wf, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".github", "workflows", "releases.yml"))
	if err != nil {
		t.Skipf("releases.yml: %v", err)
	}
	if !strings.Contains(string(wf), `"$RELEASE_TAG" =~ `+rule) {
		t.Fatalf("releases.yml's Sign checksums step no longer checks the tag with %s", rule)
	}
	dir, bundle, _ := release(t)
	key := env(map[string]string{KeyEnv: hex.EncodeToString(testSeed)})
	for _, c := range []struct {
		tag  string
		code int
	}{
		{"branch-" + strings.Repeat("a", 57), 0}, // 64 characters
		{"branch-" + strings.Repeat("a", 58), 1}, // 65
		{"-branch", 1},
	} {
		args := []string{"-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-repo", testRepo, "-tag", c.tag,
			"-commit", testCommit, "-bundle", filepath.Join(dir, bundle)}
		var stdout, stderr bytes.Buffer
		if code := run(args, key, &stdout, &stderr); code != c.code {
			t.Errorf("tag %q (%d characters): exit %d, want %d: %s", c.tag, len(c.tag), code, c.code, stderr.String())
		}
	}
}

// TestRoundTripThroughForkrel: a signature this tool writes is accepted by forkrel.Fetch's
// check (VerifySums) as ikemen-host runs it; -modules takes a bundle file; -verify works
// without -repo/-tag and, without -pub, checks with the keys built into ikemen-host.
func TestRoundTripThroughForkrel(t *testing.T) {
	dir, bundle, digest := release(t)
	key := map[string]string{KeyEnv: base64.StdEncoding.EncodeToString(testSeed)}
	pub := ed25519.NewKeyFromSeed(testSeed).Public().(ed25519.PublicKey)
	var stdout, stderr bytes.Buffer
	args := []string{"-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-repo", testRepo, "-tag", testTag,
		"-commit", testCommit, "-modules", filepath.Join(dir, bundle)}
	if code := run(args, env(key), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "not in forkrel.ReleaseKeys") {
		t.Fatalf("a test key was not reported as foreign: %s", stdout.String())
	}
	// -require refuses a key that ikemen-host does not have built in, and writes nothing.
	out := filepath.Join(dir, "required.sig")
	stderr.Reset()
	if code := run(append(args, "-require", "-out", out), env(key), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "not in forkrel.ReleaseKeys") {
		t.Fatalf("-require with a foreign key: exit %d, %s", code, stderr.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("-require with a foreign key wrote %s: %v", out, err)
	}
	sig, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt.sig"))
	sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS.txt"))
	s, err := forkrel.VerifySums([]ed25519.PublicKey{pub}, testRepo, testTag, sums, sig)
	if err != nil {
		t.Fatal(err)
	}
	if s.ModulesDigest != digest || s.Commit != testCommit || len(s.Files) != 2 {
		t.Fatalf("verified %+v", s)
	}

	stdout.Reset()
	verify := []string{"-verify", "-sums", filepath.Join(dir, "SHA256SUMS.txt"), "-pub", hostproto.FormatPublicKey(pub)}
	if code := run(verify, env(nil), &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), testRepo+" "+testTag) {
		t.Fatalf("verify without repo/tag: exit %d, %s", code, stdout.String())
	}
	if code := run(append(verify, "-commit", strings.Repeat("f", 40)), env(nil), &stdout, &stderr); code != 1 {
		t.Fatalf("verify with another commit: exit %d", code)
	}
	// Without -pub only the built-in release key counts, and the test key is not it.
	stderr.Reset()
	if code := run(verify[:3], env(nil), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "unsigned") {
		t.Fatalf("verify with the built-in keys: exit %d, %s", code, stderr.String())
	}
	// A bundle given with -modules that differs from its sums line is refused.
	data, _ := os.ReadFile(filepath.Join(dir, bundle))
	if err := os.WriteFile(filepath.Join(dir, bundle), append(data, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(args, env(key), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "does not match") {
		t.Fatalf("changed -modules bundle: exit %d, %s", code, stderr.String())
	}
}
