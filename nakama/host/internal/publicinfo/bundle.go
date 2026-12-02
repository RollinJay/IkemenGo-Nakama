package publicinfo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ErrBadBundle is returned (wrapped) for a modules bundle that breaks the §3.2 rules or does not
// match its expected sha256 or modules digest.
var ErrBadBundle = errors.New("publicinfo: bad modules bundle")

var moduleNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.lua$`)

var hexSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// moduleFiles reads the top-level *.lua files of dir under the §3.2 bundle rules: no
// subfolders, regular files only, names matching ^[A-Za-z0-9_.-]+\.lua$, at most 64 files
// and 4 MiB in all. Other files are ignored. The names come back sorted.
func moduleFiles(dir string) (names []string, contents map[string][]byte, err error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("publicinfo: modules: %w", err)
	}
	contents = map[string][]byte{}
	total := 0
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() {
			return nil, nil, fmt.Errorf("publicinfo: modules: %s is a folder (modules are top-level .lua files only)", name)
		}
		if !strings.HasSuffix(name, ".lua") {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, nil, fmt.Errorf("publicinfo: modules: %s is not a regular file", name)
		}
		if !moduleNameRe.MatchString(name) {
			return nil, nil, fmt.Errorf("publicinfo: modules: %q is not a valid module file name", name)
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, fmt.Errorf("publicinfo: modules: %w", err)
		}
		total += len(b)
		if total > hostproto.MaxModuleBytes {
			return nil, nil, fmt.Errorf("publicinfo: modules: more than %d bytes in all", hostproto.MaxModuleBytes)
		}
		names = append(names, name)
		contents[name] = b
	}
	if len(names) == 0 {
		return nil, nil, errors.New("publicinfo: modules: no .lua files")
	}
	if len(names) > hostproto.MaxModuleFiles {
		return nil, nil, fmt.Errorf("publicinfo: modules: %d .lua files (at most %d)", len(names), hostproto.MaxModuleFiles)
	}
	sort.Strings(names)
	return names, contents, nil
}

// bundleBytes is the deterministic tar.gz of the files (§3.2): entries sorted, mode 0644, uid
// and gid 0, mtime 0, no folders, gzip header mtime 0.
func bundleBytes(names []string, contents map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gz.Header.ModTime = time.Time{}
	gz.Header.Name = ""
	tw := tar.NewWriter(gz)
	for _, name := range names {
		b := contents[name]
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(b)),
			ModTime:  time.Unix(0, 0),
			Format:   tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BuildModulesBundle writes the deterministic modules bundle of modulesDir (§3.2) to
// outDir/<hexSHA256>.tar.gz and returns the tarball's sha256 (hex) and the modules digest
// (hostproto.ModulesDigest). The same files always give the same bytes.
func BuildModulesBundle(modulesDir, outDir string) (hexSHA256, digest string, err error) {
	names, contents, err := moduleFiles(modulesDir)
	if err != nil {
		return "", "", err
	}
	digest, err = hostproto.ModulesDigest(os.DirFS(modulesDir))
	if err != nil {
		return "", "", fmt.Errorf("publicinfo: %w", err)
	}
	data, err := bundleBytes(names, contents)
	if err != nil {
		return "", "", fmt.Errorf("publicinfo: bundle: %w", err)
	}
	sum := sha256.Sum256(data)
	hexSHA256 = hex.EncodeToString(sum[:])
	if err := writeFileAtomic(filepath.Join(outDir, hexSHA256+".tar.gz"), data, 0o644); err != nil {
		return "", "", err
	}
	return hexSHA256, digest, nil
}

// BundlePath is where a volunteer keeps a downloaded modules bundle: <root>/bundles/<hex>.tar.gz.
// ModulesSource "bundle:<hex>" (store.ServerConfig) names it, and the supervisor deploys it
// from this same place (it is supervisor.BundlePath).
func BundlePath(st *store.Store, hexSHA256 string) string {
	return supervisor.BundlePath(st, hexSHA256)
}

// ExtractBundle checks a modules bundle and unpacks it into destDir, which must not exist yet
// or be empty. The tarball's sha256 must equal wantSHA256 (hex) and the unpacked files' modules
// digest wantDigest (either may be "" to skip that comparison). Only regular files with module
// names are accepted, at most 64 and 4 MiB in all, with no folders, links or repeated names.
// On an error destDir is removed again.
func ExtractBundle(archive, wantSHA256, wantDigest, destDir string) (err error) {
	data, err := os.ReadFile(archive)
	if err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	if len(data) > hostproto.MaxModuleBytes+(1<<20) {
		return fmt.Errorf("%w: archive too large", ErrBadBundle)
	}
	if wantSHA256 != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != strings.ToLower(strings.TrimPrefix(wantSHA256, "sha256:")) {
			return fmt.Errorf("%w: sha256 does not match", ErrBadBundle)
		}
	}
	files, err := readBundle(data)
	if err != nil {
		return err
	}
	if ents, err := os.ReadDir(destDir); err == nil && len(ents) > 0 {
		return fmt.Errorf("publicinfo: %s is not empty", destDir)
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	defer func() {
		if err != nil {
			os.RemoveAll(destDir)
		}
	}()
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(destDir, name), b, 0o644); err != nil {
			return fmt.Errorf("publicinfo: %w", err)
		}
	}
	if wantDigest != "" {
		got, err := hostproto.ModulesDigest(os.DirFS(destDir))
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadBundle, err)
		}
		if got != wantDigest {
			return fmt.Errorf("%w: modules digest does not match the settings", ErrBadBundle)
		}
	}
	return nil
}

// readBundle reads a bundle's files under the §3.2 rules.
func readBundle(data []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadBundle, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	total := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadBundle, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: %q is not a regular file", ErrBadBundle, hdr.Name)
		}
		if !moduleNameRe.MatchString(hdr.Name) {
			return nil, fmt.Errorf("%w: %q is not a module file name", ErrBadBundle, hdr.Name)
		}
		if _, dup := files[hdr.Name]; dup {
			return nil, fmt.Errorf("%w: %q twice", ErrBadBundle, hdr.Name)
		}
		if len(files) >= hostproto.MaxModuleFiles {
			return nil, fmt.Errorf("%w: more than %d files", ErrBadBundle, hostproto.MaxModuleFiles)
		}
		b, err := io.ReadAll(io.LimitReader(tr, int64(hostproto.MaxModuleBytes-total)+1))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadBundle, err)
		}
		total += len(b)
		if total > hostproto.MaxModuleBytes {
			return nil, fmt.Errorf("%w: more than %d bytes unpacked", ErrBadBundle, hostproto.MaxModuleBytes)
		}
		files[hdr.Name] = b
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: no files", ErrBadBundle)
	}
	return files, nil
}

// writeFileAtomic writes data to a temporary file next to path, then renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	if err := f.Chmod(perm); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("publicinfo: %w", err)
	}
	ok = true
	return nil
}

// WriteFileAtomic writes a public file (served by Caddy or copied to an export folder) through
// a temporary file and a rename, so a reader never sees half a file.
func WriteFileAtomic(path string, data []byte) error { return writeFileAtomic(path, data, 0o644) }

// ValidBundleHex tells whether s is a bundle name (64 lowercase hex characters).
func ValidBundleHex(s string) bool { return hexSHA256Re.MatchString(s) }
