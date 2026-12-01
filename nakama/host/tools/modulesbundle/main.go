// Command modulesbundle writes the deterministic Nakama modules bundle of a release (spec §3.2):
// the top-level *.lua files of a modules folder as a tar.gz whose bytes depend only on the files
// (publicinfo.BuildModulesBundle, the same builder ikemen-host uses for a creator's bundle).
//
//	go run ./nakama/host/tools/modulesbundle -modules nakama/modules -out Ikemen_GO-v1.2.3-nakama-modules.tar.gz
//
// It prints the tarball's sha256 and the modules digest as "sha256=<hex>" and
// "digest=sha256:<hex>" lines, which a workflow step can append to $GITHUB_OUTPUT.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "modulesbundle:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("modulesbundle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modules := fs.String("modules", "nakama/modules", "the modules `folder` (top-level .lua files)")
	out := fs.String("out", "", "the bundle `file` to write (.tar.gz)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() > 0 {
		return errors.New("usage: modulesbundle -modules <folder> -out <file.tar.gz>")
	}
	hexSum, digest, err := build(*modules, *out)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "sha256=%s\ndigest=%s\n", hexSum, digest)
	return nil
}

// build writes the bundle of modulesDir to out and returns its sha256 (hex) and modules digest.
func build(modulesDir, out string) (hexSum, digest string, err error) {
	dir := filepath.Dir(out)
	tmp, err := os.MkdirTemp(dir, ".modulesbundle-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	hexSum, digest, err = publicinfo.BuildModulesBundle(modulesDir, tmp)
	if err != nil {
		return "", "", err
	}
	if err := os.Rename(filepath.Join(tmp, hexSum+".tar.gz"), out); err != nil {
		return "", "", err
	}
	return hexSum, digest, nil
}
