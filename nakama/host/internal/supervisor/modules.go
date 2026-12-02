package supervisor

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Modules limits (spec §3.2).
const (
	maxModuleFiles = 64
	maxModuleBytes = 4 << 20
)

var moduleNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.lua$`)
var hexSHARE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// BundlePath is the one place a modules bundle (ModulesSource "bundle:<hex>") is kept:
// <root>/bundles/<hex>.tar.gz. Bundles are content-addressed, so servers share them; the
// regional flows store downloads here (publicinfo.BundlePath is this function) and the
// supervisor deploys from here.
func BundlePath(st *store.Store, hexSHA string) string {
	return st.Path("bundles", hexSHA+".tar.gz")
}

// ModulesBundlePath is BundlePath; id is not used. It is kept for callers written when each
// server had its own copy.
func ModulesBundlePath(st *store.Store, id, hexSHA string) string {
	return BundlePath(st, hexSHA)
}

// legacyBundlePath is where earlier builds expected a server's bundle:
// servers/<id>/bundles/<hex>.tar.gz. It is read only when BundlePath has none.
func legacyBundlePath(st *store.Store, id, hexSHA string) string {
	return st.Path("servers", id, "bundles", hexSHA+".tar.gz")
}

// LoadModules reads the modules a server's ModulesSource names: "embedded" (or empty) for the
// fork modules built into ikemen-host, "folder:<abs path>" for the top-level *.lua files of a
// folder, "bundle:<sha256 hex>" for a bundle at BundlePath, checked against that hash.
func LoadModules(st *store.Store, id, source string) (map[string][]byte, error) {
	kind, arg, _ := strings.Cut(source, ":")
	switch kind {
	case "", "embedded":
		return readModulesFS(ikemenmodules.FS)
	case "folder":
		if !filepath.IsAbs(arg) {
			return nil, fmt.Errorf("modules folder %q is not an absolute path", arg)
		}
		return readModulesFS(os.DirFS(arg))
	case "bundle":
		if !hexSHARE.MatchString(arg) {
			return nil, fmt.Errorf("modules bundle %q is not a sha256", arg)
		}
		b, err := os.ReadFile(BundlePath(st, arg))
		if errors.Is(err, fs.ErrNotExist) {
			b, err = os.ReadFile(legacyBundlePath(st, id, arg))
		}
		if err != nil {
			return nil, fmt.Errorf("modules bundle: %w", err)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != arg {
			return nil, errors.New("modules bundle: its sha256 does not match")
		}
		return readBundle(b)
	}
	return nil, fmt.Errorf("unknown modules source %q", source)
}

// readModulesFS reads the top-level *.lua regular files of fsys.
func readModulesFS(fsys fs.FS) (map[string][]byte, error) {
	ents, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	total := 0
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".lua") || !e.Type().IsRegular() {
			continue
		}
		if !moduleNameRE.MatchString(e.Name()) {
			return nil, fmt.Errorf("module name %q not allowed", e.Name())
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		total += len(b)
		out[e.Name()] = b
		if len(out) > maxModuleFiles || total > maxModuleBytes {
			return nil, errors.New("too many or too large modules")
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no .lua modules found")
	}
	return out, nil
}

// readBundle reads a modules bundle (deterministic tar.gz, §3.2): regular files only, allowed
// names, no folders, within the limits.
func readBundle(b []byte) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("modules bundle: %w", err)
	}
	tr := tar.NewReader(zr)
	out := map[string][]byte{}
	total := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("modules bundle: %w", err)
		}
		if h.Typeflag != tar.TypeReg || !moduleNameRE.MatchString(h.Name) {
			return nil, fmt.Errorf("modules bundle: entry %q not allowed", h.Name)
		}
		if _, dup := out[h.Name]; dup {
			return nil, fmt.Errorf("modules bundle: %q twice", h.Name)
		}
		if h.Size < 0 || total+int(h.Size) > maxModuleBytes || len(out) >= maxModuleFiles {
			return nil, errors.New("modules bundle: too many or too large files")
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil || int64(len(data)) != h.Size {
			return nil, errors.New("modules bundle: bad entry")
		}
		total += len(data)
		out[h.Name] = data
	}
	if len(out) == 0 {
		return nil, errors.New("modules bundle: empty")
	}
	return out, nil
}

// DeployModules writes the server's modules into servers/<id>/modules: first modules.new/,
// then a rename, so Nakama never sees half a set. It returns the folder and its modules digest.
func DeployModules(st *store.Store, c store.ServerConfig) (dir, digest string, err error) {
	files, err := LoadModules(st, c.ID, c.ModulesSource)
	if err != nil {
		return "", "", err
	}
	dir = st.Path("servers", c.ID, "modules")
	tmp, old := dir+".new", dir+".old"
	if err := os.RemoveAll(tmp); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", "", err
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o600); err != nil {
			return "", "", err
		}
	}
	os.RemoveAll(old)
	if _, err := os.Lstat(dir); err == nil {
		if err := os.Rename(dir, old); err != nil {
			return "", "", err
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		os.Rename(old, dir)
		return "", "", err
	}
	os.RemoveAll(old)
	digest, err = hostproto.ModulesDigest(os.DirFS(dir))
	if err != nil {
		return "", "", err
	}
	return dir, digest, nil
}
