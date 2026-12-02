// Command signsums signs a fork release's SHA256SUMS.txt for ikemen-host (spec §3.8): it writes
// SHA256SUMS.txt.sig, a KindReleaseSums envelope signed with the release key whose public half
// is built into ikemen-host (forkrel.ReleaseKeys). The release workflow runs it after the sums
// are made:
//
//	IKEMEN_RELEASE_SIGNING_KEY=<64 hex seed> go run ./nakama/host/internal/cli/cmd/signsums \
//	    -repo owner/repo -tag v1.2.3 -commit <sha> -sums SHA256SUMS.txt -modules <bundle.tar.gz> -out SHA256SUMS.txt.sig
//
// Without the secret it fails, unless -dry-run is given (forks without the key), in which case
// it only checks its inputs and writes nothing.
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "signsums:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("signsums", flag.ContinueOnError)
	repo := fs.String("repo", "", "owner/repo")
	tag := fs.String("tag", "", "release tag")
	commit := fs.String("commit", "", "release commit")
	sums := fs.String("sums", "SHA256SUMS.txt", "the sums file")
	modules := fs.String("modules", "", "the release's modules bundle (its modules digest is signed)")
	out := fs.String("out", "SHA256SUMS.txt.sig", "the signature file to write")
	dry := fs.Bool("dry-run", false, "check the inputs only (no signing key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *repo == "" || *tag == "" || *commit == "" {
		return errors.New("-repo, -tag and -commit are required")
	}
	sumsTxt, err := os.ReadFile(*sums)
	if err != nil {
		return err
	}
	if _, err := forkrel.ParseSums(sumsTxt); err != nil {
		return err
	}
	digest := ""
	if *modules != "" {
		dir, err := os.MkdirTemp("", "signsums-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if err := publicinfo.ExtractBundle(*modules, "", "", dir+"/m"); err != nil {
			return err
		}
		if digest, err = hostproto.ModulesDigest(os.DirFS(dir + "/m")); err != nil {
			return err
		}
	}
	seedHex := strings.TrimSpace(os.Getenv("IKEMEN_RELEASE_SIGNING_KEY"))
	if seedHex == "" {
		if *dry {
			fmt.Println("dry run: inputs are valid; no signing key, nothing written")
			return nil
		}
		return errors.New("IKEMEN_RELEASE_SIGNING_KEY is not set (use -dry-run in forks without it)")
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("IKEMEN_RELEASE_SIGNING_KEY must be a 32-byte seed in hex")
	}
	key := ed25519.NewKeyFromSeed(seed)
	sig, err := forkrel.SignSums(key, *repo, *tag, *commit, sumsTxt, digest)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, sig, 0o644); err != nil {
		return err
	}
	fmt.Printf("signed %s for %s %s with %s\n", *out, *repo, *tag, hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey)))
	return nil
}
