// Command signsums signs a fork release's SHA256SUMS.txt for IKEMEN Server Host (spec §3.8).
//
// The release workflow runs it after the checksums step:
//
//	go run ./nakama/host/tools/signsums -sums SHA256SUMS.txt -out SHA256SUMS.txt.sig \
//	    -repo owner/name -tag v1.2.3 -commit <sha> -bundle Ikemen_GO-v1.2.3-nakama-modules.tar.gz
//
// The signature file is a KindReleaseSums envelope (forkrel.SignSums) over the exact
// SHA256SUMS.txt bytes, naming the repository, tag and commit, and the modules digest of the
// release's modules bundle. ikemen-host accepts fork downloads only when the signature verifies
// with a key built into it (forkrel.ReleaseKeys).
//
// Every signature it makes is checked with forkrel.VerifySums, the same check ikemen-host runs
// on a downloaded release, before it is written.
//
// The private key comes only from the environment variable IKEMEN_RELEASE_SIGNING_KEY (a
// 32-byte Ed25519 seed as 64 hex characters, or base64), never from the command line, and is
// never printed. Without it the tool makes a dry run: it checks every input, signs with a
// throwaway key, verifies the result and writes no signature file. -dry-run does the same even
// when the key is set. -require turns a missing key, or a key ikemen-host does not have built in
// (forkrel.ReleaseKeys), into an error.
//
// -modules takes a modules folder or a modules bundle (.tar.gz) instead of -bundle; a bundle
// given there need not be listed in the sums (but must match its line when it is).
//
// Other modes:
//
//	signsums -genkey <file>          make a new release key: the seed goes to <file> (0600), the
//	                                 public key (for forkrel.ReleaseKeys) is printed
//	signsums -verify -sums SHA256SUMS.txt [-sig SHA256SUMS.txt.sig] [-pub ed25519:…] [-repo -tag -commit]
//	                                 check a signature as ikemen-host does; without -pub, with the
//	                                 keys built into ikemen-host (forkrel.ReleaseKeys)
//
// This is the fork's only release signer.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// KeyEnv names the environment variable that holds the release signing key.
const KeyEnv = "IKEMEN_RELEASE_SIGNING_KEY"

// errUsage marks a command-line mistake (exit status 2).
var errUsage = errors.New("usage")

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run is main without the process: it returns the exit status.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	err := runErr(args, getenv, stdout, stderr)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprintln(stderr, "signsums:", err)
		return 2
	default:
		fmt.Fprintln(stderr, "signsums:", err)
		return 1
	}
}

type options struct {
	sums, out, sig       string
	repo, tag, commit    string
	bundle, modules, pub string
	genkey               string
	verify, require, dry bool
}

func runErr(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	var o options
	fs := flag.NewFlagSet("signsums", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.sums, "sums", "", "the release's `SHA256SUMS.txt`")
	fs.StringVar(&o.out, "out", "", "where to write the signature (default: <sums>.sig)")
	fs.StringVar(&o.repo, "repo", "", "the repository, `owner/name`")
	fs.StringVar(&o.tag, "tag", "", "the release tag")
	fs.StringVar(&o.commit, "commit", "", "the release's commit (40 hex characters)")
	fs.StringVar(&o.bundle, "bundle", "", "the release's modules bundle (tar.gz); its modules digest is signed")
	fs.StringVar(&o.modules, "modules", "", "a modules folder or bundle (.tar.gz) whose digest is signed (instead of -bundle)")
	fs.BoolVar(&o.require, "require", false, "fail when "+KeyEnv+" is not set (no dry run) or holds a key that is not in forkrel.ReleaseKeys")
	fs.BoolVar(&o.dry, "dry-run", false, "check and sign with a throwaway key even when a key is set")
	fs.StringVar(&o.genkey, "genkey", "", "write a new release key seed to this `file` and print its public key")
	fs.BoolVar(&o.verify, "verify", false, "verify -sig against -sums with -pub instead of signing")
	fs.StringVar(&o.sig, "sig", "", "the signature to verify (default: <sums>.sig)")
	fs.StringVar(&o.pub, "pub", "", "the public key to verify with (ed25519:…; default: the keys built into ikemen-host)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
	}
	switch {
	case o.genkey != "":
		return genKey(o.genkey, stdout)
	case o.verify:
		return verifyMode(o, stdout)
	default:
		return signMode(o, getenv, stdout)
	}
}

// genKey writes a new seed to path (which must not exist yet) and prints the public key.
func genKey(path string, stdout io.Writer) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s already exists; not replacing a key", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	data := []byte(hex.EncodeToString(priv.Seed()) + "\n")
	defer clear(data)
	if err := privfile.Write(path, data); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Wrote the new release key's seed to %s (readable by you only).\n", path)
	fmt.Fprintf(stdout, "Store its contents as the repository secret %s, then keep the file offline or delete it.\n", KeyEnv)
	fmt.Fprintf(stdout, "public key:  %s\n", hostproto.FormatPublicKey(pub))
	fmt.Fprintf(stdout, "fingerprint: %s\n", hostproto.Fingerprint(pub))
	fmt.Fprintln(stdout, "Add the public key to forkrel.ReleaseKeys (nakama/host/internal/forkrel) so ikemen-host trusts it.")
	return nil
}

// signMode signs (or dry-runs) the sums file.
func signMode(o options, getenv func(string) string, stdout io.Writer) error {
	if o.sums == "" || o.repo == "" || o.tag == "" || o.commit == "" {
		return fmt.Errorf("%w: -sums, -repo, -tag and -commit are required", errUsage)
	}
	if o.bundle != "" && o.modules != "" {
		return fmt.Errorf("%w: give -bundle or -modules, not both", errUsage)
	}
	if o.out == "" {
		o.out = o.sums + ".sig"
	}
	sums, err := os.ReadFile(o.sums)
	if err != nil {
		return err
	}
	files, err := forkrel.ParseSums(sums)
	if err != nil {
		return err
	}
	digest, err := modulesDigest(o, files)
	if err != nil {
		return err
	}

	secret := strings.TrimSpace(getenv(KeyEnv))
	dry := o.dry || secret == ""
	if secret == "" && o.require {
		return fmt.Errorf("%s is not set, and -require asks for a real signature", KeyEnv)
	}
	var key ed25519.PrivateKey
	if dry {
		_, key, err = ed25519.GenerateKey(rand.Reader)
	} else {
		key, err = parseKey(secret)
	}
	if err != nil {
		return err
	}
	defer clear(key)
	pub := key.Public().(ed25519.PublicKey)

	sig, err := forkrel.SignSums(key, o.repo, o.tag, o.commit, sums, digest)
	if err != nil {
		return err
	}
	if err := checkSignature(sig, sums, pub, o.repo, o.tag, o.commit, digest, len(files)); err != nil {
		return fmt.Errorf("the new signature does not verify: %w", err)
	}

	if dry {
		why := "-dry-run"
		if secret == "" {
			why = KeyEnv + " is not set"
		}
		fmt.Fprintf(stdout, "Dry run (%s): %s (%d files, modules digest %s) checked and signed with a throwaway key; %s was not written.\n",
			why, filepath.Base(o.sums), len(files), orNone(digest), filepath.Base(o.out))
		if getenv("GITHUB_ACTIONS") == "true" {
			fmt.Fprintf(stdout, "::warning title=Release not signed::%s; ikemen-host will treat this release as unsigned.\n", why)
		}
		return nil
	}
	if o.require && !builtIn(pub) {
		// A signature no ikemen-host build trusts is no signature: with -require, fail.
		return fmt.Errorf("the key in %s (%s) is not in forkrel.ReleaseKeys, and -require asks for a signature ikemen-host trusts",
			KeyEnv, hostproto.Fingerprint(pub))
	}
	if err := os.WriteFile(o.out, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Signed %s (%d files, modules digest %s) for %s %s: wrote %s.\n",
		filepath.Base(o.sums), len(files), orNone(digest), o.repo, o.tag, filepath.Base(o.out))
	fmt.Fprintf(stdout, "signing key: %s (%s)\n", hostproto.FormatPublicKey(pub), hostproto.Fingerprint(pub))
	if !builtIn(pub) {
		msg := "this key is not in forkrel.ReleaseKeys, so ikemen-host builds from this tree treat the release as unsigned"
		if getenv("GITHUB_ACTIONS") == "true" {
			fmt.Fprintf(stdout, "::warning title=Release key not built in::%s.\n", msg)
		} else {
			fmt.Fprintf(stdout, "warning: %s.\n", msg)
		}
	}
	return nil
}

// verifyMode checks an existing signature file the way ikemen-host does (forkrel.VerifySums).
func verifyMode(o options, stdout io.Writer) error {
	if o.sums == "" {
		return fmt.Errorf("%w: -verify needs -sums", errUsage)
	}
	if o.sig == "" {
		o.sig = o.sums + ".sig"
	}
	keys := forkrel.ReleaseKeys
	if o.pub != "" {
		pub, err := hostproto.ParsePublicKey(o.pub)
		if err != nil {
			return err
		}
		keys = []ed25519.PublicKey{pub}
	}
	sums, err := os.ReadFile(o.sums)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(o.sig)
	if err != nil {
		return err
	}
	repo, tag := o.repo, o.tag
	if repo == "" || tag == "" {
		// Not given: take them from the signature, which VerifySums then checks.
		env, err := hostproto.UnmarshalEnvelope(sig)
		if err != nil {
			return err
		}
		rs, err := hostproto.OpenReleaseSums(env, keys)
		if err != nil {
			return fmt.Errorf("%w: %v", forkrel.ErrUnsigned, err)
		}
		if repo == "" {
			repo = rs.Repo
		}
		if tag == "" {
			tag = rs.Tag
		}
	}
	s, err := forkrel.VerifySums(keys, repo, tag, sums, sig)
	if err != nil {
		return err
	}
	if o.commit != "" && !strings.EqualFold(o.commit, s.Commit) {
		return fmt.Errorf("the signature names commit %q, not %q", s.Commit, o.commit)
	}
	fmt.Fprintf(stdout, "OK: %s %s commit %s, %d files, modules digest %s\n", repo, s.Tag, s.Commit, len(s.Files), orNone(s.ModulesDigest))
	return nil
}

// modulesDigest returns the digest to sign: of the bundle's files (which must be listed in the
// sums with the same sha256), of a modules folder, or "" when neither is given.
func modulesDigest(o options, files map[string]string) (string, error) {
	switch {
	case o.bundle != "":
		data, err := os.ReadFile(o.bundle)
		if err != nil {
			return "", err
		}
		name := filepath.Base(o.bundle)
		want, ok := files[name]
		if !ok {
			return "", fmt.Errorf("the modules bundle %s is not listed in %s", name, filepath.Base(o.sums))
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != want {
			return "", fmt.Errorf("the modules bundle %s does not match its line in %s", name, filepath.Base(o.sums))
		}
		return bundleDigest(o.bundle, want)
	case o.modules != "":
		fi, err := os.Stat(o.modules)
		if err != nil {
			return "", err
		}
		if fi.IsDir() {
			return hostproto.ModulesDigest(os.DirFS(o.modules))
		}
		// A bundle file: checked against its sums line when it has one.
		data, err := os.ReadFile(o.modules)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		have := hex.EncodeToString(sum[:])
		if want, ok := files[filepath.Base(o.modules)]; ok && want != have {
			return "", fmt.Errorf("the modules bundle %s does not match its line in %s", filepath.Base(o.modules), filepath.Base(o.sums))
		}
		return bundleDigest(o.modules, have)
	}
	return "", nil
}

// bundleDigest unpacks a modules bundle (whose sha256 is wantHex) and returns its modules digest.
func bundleDigest(path, wantHex string) (string, error) {
	tmp, err := os.MkdirTemp("", "signsums-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "modules")
	if err := publicinfo.ExtractBundle(path, wantHex, "", dir); err != nil {
		return "", err
	}
	return hostproto.ModulesDigest(os.DirFS(dir))
}

// parseKey reads the signing key: a 32-byte seed, or a 64-byte private key (seed then public
// key), as hex or base64. Errors never contain the value.
func parseKey(s string) (ed25519.PrivateKey, error) {
	s = strings.TrimSpace(s)
	var raw []byte
	if b, err := hex.DecodeString(s); err == nil {
		raw = b
	} else {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if b, err := enc.DecodeString(s); err == nil {
				raw = b
				break
			}
		}
	}
	defer clear(raw)
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		k := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
		if !bytes.Equal(k[ed25519.SeedSize:], raw[ed25519.SeedSize:]) {
			clear(k)
			return nil, fmt.Errorf("%s: its public half does not belong to its seed", KeyEnv)
		}
		return k, nil
	}
	return nil, fmt.Errorf("%s is not an Ed25519 seed (32 bytes as 64 hex characters or base64)", KeyEnv)
}

// checkSignature verifies a signature just made with forkrel.VerifySums, the check ikemen-host
// runs on a downloaded release, and compares every field with the inputs.
func checkSignature(sig, sums []byte, pub ed25519.PublicKey, repo, tag, commit, digest string, nfiles int) error {
	s, err := forkrel.VerifySums([]ed25519.PublicKey{pub}, repo, tag, sums, sig)
	if err != nil {
		return err
	}
	if s.Repo != repo || s.Tag != tag || s.Commit != commit || s.ModulesDigest != digest || len(s.Files) != nfiles {
		return errors.New("the signed fields differ from the inputs")
	}
	return nil
}

func builtIn(pub ed25519.PublicKey) bool {
	for _, k := range forkrel.ReleaseKeys {
		if k.Equal(pub) {
			return true
		}
	}
	return false
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
