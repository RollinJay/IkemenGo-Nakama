package programs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/download"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// ErrPGMajor is returned when a PostgreSQL version's major number differs from a server's data
// folder (servers/*/pg/PG_VERSION): zonky ships no pg_upgrade, so it could not be read.
var ErrPGMajor = errors.New("programs: PostgreSQL major version differs from an existing data folder")

// Installer downloads programs into the data root's version-free folders.
type Installer struct {
	St       *store.Store
	Client   *http.Client // for the downloads; nil means a plain client
	Progress func(p Program, done, total int64)

	// Optional; the zero values mean the embedded manifest, this computer's OS and
	// architecture, and $IKEMEN_HOST_PROGRAMS_CACHE or <root>/programs/.cache.
	Manifest     *Manifest
	GOOS, GOARCH string
	CacheDir     string
}

func (i *Installer) manifest() Manifest {
	if i.Manifest != nil {
		return *i.Manifest
	}
	return Embedded()
}

func (i *Installer) platform() (string, string) {
	goos, goarch := i.GOOS, i.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return goos, goarch
}

func (i *Installer) cacheDir() string {
	if i.CacheDir != "" {
		return i.CacheDir
	}
	if d := os.Getenv("IKEMEN_HOST_PROGRAMS_CACHE"); d != "" {
		return d
	}
	return i.St.Path("programs", ".cache")
}

func exeName(p Program, goos string) string {
	if goos == "windows" {
		return string(p) + ".exe"
	}
	return string(p)
}

// Dir returns the version-free folder of p (programs/<p>).
func Dir(st *store.Store, p Program) string { return st.Path("programs", string(p)) }

// Path returns the version-free path a ProgramRef names for a download: the executable for
// Nakama and Caddy, the folder holding bin/ for PostgreSQL.
func Path(st *store.Store, p Program, goos string) string {
	if p == PostgreSQL {
		return Dir(st, p)
	}
	return filepath.Join(Dir(st, p), exeName(p, goos))
}

// Install downloads p's version ("" means the manifest default) for this platform, checks its
// sha256, and unpacks it into programs/<p>.new/ with a VERSION file. It stops nothing; Swap
// moves it into programs/<p>/ while the servers are stopped. On a first install (no
// programs/<p>/ yet) Install swaps it in at once. Downloads are kept in the cache folder by
// sha256, so a second install of the same asset does not download again.
func (i *Installer) Install(ctx context.Context, p Program, version string) (store.ProgramRef, error) {
	m := i.manifest()
	if version == "" {
		version = m.Default(p)
	}
	goos, goarch := i.platform()
	a, err := m.Asset(p, version, goos, goarch)
	if err != nil {
		return store.ProgramRef{}, err
	}
	if p == PostgreSQL {
		if err := checkPGMajor(i.St, version); err != nil {
			return store.ProgramRef{}, err
		}
	}
	archive, err := i.fetch(ctx, p, a)
	if err != nil {
		return store.ProgramRef{}, err
	}
	progDir := i.St.Path("programs")
	work, err := os.MkdirTemp(progDir, ".extract-")
	if err != nil {
		return store.ProgramRef{}, fmt.Errorf("programs: %w", err)
	}
	defer os.RemoveAll(work)
	if err := download.Extract(archive, a.Archive, work); err != nil {
		return store.ProgramRef{}, err
	}
	newDir := Dir(i.St, p) + ".new"
	if err := os.RemoveAll(newDir); err != nil {
		return store.ProgramRef{}, fmt.Errorf("programs: %w", err)
	}
	if err := layout(p, goos, work, newDir); err != nil {
		return store.ProgramRef{}, err
	}
	if p == PostgreSQL && goos == "windows" && runtime.GOOS == "windows" {
		// App-local VC++ runtime copies ship next to ikemen-host.exe when the CI found the
		// import (§3.8 note 3); copy them when System32 lacks them. Missing ones are reported
		// by MissingVCRuntime on the Programs page.
		if exe, err := os.Executable(); err == nil {
			CopyVCRuntime(newDir, filepath.Dir(exe))
		}
	}
	if err := os.WriteFile(filepath.Join(newDir, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		return store.ProgramRef{}, fmt.Errorf("programs: %w", err)
	}
	if _, err := os.Lstat(Dir(i.St, p)); errors.Is(err, fs.ErrNotExist) {
		if err := i.Swap(p); err != nil {
			return store.ProgramRef{}, err
		}
	}
	return store.ProgramRef{Version: version, Path: Path(i.St, p, goos), Source: "download"}, nil
}

// fetch returns a verified archive in the cache, downloading it when needed.
func (i *Installer) fetch(ctx context.Context, p Program, a Asset) (string, error) {
	dir := i.cacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("programs: %w", err)
	}
	ext := map[download.Kind]string{download.TarGz: ".tar.gz", download.Zip: ".zip", download.JarTxz: ".jar"}[a.Archive]
	dest := filepath.Join(dir, strings.ToLower(a.SHA256)+ext)
	if err := download.CheckFile(dest, a.SHA256); err == nil {
		return dest, nil
	}
	var progress func(done, total int64)
	if i.Progress != nil {
		progress = func(done, total int64) {
			if total < 0 {
				total = a.Size
			}
			i.Progress(p, done, total)
		}
	}
	if err := download.File(ctx, i.Client, a.URL, a.SHA256, dest, progress); err != nil {
		return "", err
	}
	return dest, nil
}

// layout moves the unpacked files into newDir: the single executable (plus license files next
// to it) for Nakama and Caddy, the folder holding bin/postgres for PostgreSQL.
func layout(p Program, goos, work, newDir string) error {
	if p == PostgreSQL {
		root, err := findPGRoot(work, goos)
		if err != nil {
			return err
		}
		if err := os.Rename(root, newDir); err != nil {
			return fmt.Errorf("programs: %w", err)
		}
		return nil
	}
	exe := exeName(p, goos)
	var found []string
	err := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.EqualFold(d.Name(), exe) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	if len(found) != 1 {
		return fmt.Errorf("programs: the %s archive holds %d files named %s, want 1", p, len(found), exe)
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	if err := os.Rename(found[0], filepath.Join(newDir, exe)); err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	if err := os.Chmod(filepath.Join(newDir, exe), 0o755); err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	ents, _ := os.ReadDir(filepath.Dir(found[0]))
	for _, e := range ents {
		if e.Type().IsRegular() && strings.HasPrefix(strings.ToUpper(e.Name()), "LICENSE") {
			os.Rename(filepath.Join(filepath.Dir(found[0]), e.Name()), filepath.Join(newDir, e.Name()))
		}
	}
	return nil
}

// findPGRoot finds the folder (at most 3 levels down) whose bin/ holds the postgres executable.
func findPGRoot(work, goos string) (string, error) {
	exe := exeName("postgres", goos)
	var roots []string
	err := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel, _ := filepath.Rel(work, path); strings.Count(rel, string(filepath.Separator)) > 3 {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && d.Name() == exe && filepath.Base(filepath.Dir(path)) == "bin" {
			roots = append(roots, filepath.Dir(filepath.Dir(path)))
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("programs: %w", err)
	}
	if len(roots) != 1 {
		return "", fmt.Errorf("programs: the PostgreSQL archive holds %d bin/%s, want 1", len(roots), exe)
	}
	for _, tool := range []string{"initdb", "pg_ctl"} {
		if _, err := os.Stat(filepath.Join(roots[0], "bin", exeName(Program(tool), goos))); err != nil {
			return "", fmt.Errorf("programs: the PostgreSQL archive has no bin/%s", tool)
		}
	}
	return roots[0], nil
}

// Swap moves programs/<p>.new/ into programs/<p>/, keeping the previous files as
// programs/<p>.old/. The path stays the same, so firewall rules and autostart entries keep
// working. The servers using p must be stopped.
func (i *Installer) Swap(p Program) error {
	cur := Dir(i.St, p)
	newDir, old := cur+".new", cur+".old"
	if fi, err := os.Stat(newDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("programs: no new %s to swap in", p)
	}
	if err := os.RemoveAll(old); err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	hadCur := false
	if _, err := os.Lstat(cur); err == nil {
		if err := os.Rename(cur, old); err != nil {
			return fmt.Errorf("programs: %s is in use? %w", p, err)
		}
		hadCur = true
	}
	if err := os.Rename(newDir, cur); err != nil {
		if hadCur {
			os.Rename(old, cur)
		}
		return fmt.Errorf("programs: %w", err)
	}
	return nil
}

// UseExisting checks a program already on this computer: path is the nakama or caddy
// executable, or for PostgreSQL the folder holding bin/ (the postgres executable itself is
// accepted too). It returns the reference to save in host.json and the version it reports.
func (i *Installer) UseExisting(p Program, path string) (store.ProgramRef, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return store.ProgramRef{}, "", fmt.Errorf("programs: %w", err)
	}
	goos, _ := i.platform()
	switch p {
	case PostgreSQL:
		if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() && filepath.Base(filepath.Dir(abs)) == "bin" {
			abs = filepath.Dir(filepath.Dir(abs))
		}
		if _, err := os.Stat(filepath.Join(abs, "bin", exeName("postgres", goos))); err != nil {
			return store.ProgramRef{}, "", fmt.Errorf("programs: %s has no bin/%s", abs, exeName("postgres", goos))
		}
	case Nakama, Caddy:
		fi, err := os.Stat(abs)
		if err != nil || !fi.Mode().IsRegular() {
			return store.ProgramRef{}, "", fmt.Errorf("programs: %s is not a program file", abs)
		}
	default:
		return store.ProgramRef{}, "", fmt.Errorf("programs: unknown program %q", p)
	}
	v, err := ProbeVersion(p, abs)
	if err != nil {
		return store.ProgramRef{}, "", err
	}
	if p == PostgreSQL {
		if err := checkPGMajor(i.St, v); err != nil {
			return store.ProgramRef{}, "", err
		}
	}
	return store.ProgramRef{Version: v, Path: abs, Source: "existing"}, v, nil
}

func major(version string) string {
	m, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	return m
}

// checkPGMajor refuses version when its major number differs from any servers/*/pg/PG_VERSION.
func checkPGMajor(st *store.Store, version string) error {
	want := major(version)
	ents, err := os.ReadDir(st.Path("servers"))
	if err != nil {
		return fmt.Errorf("programs: %w", err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(st.Path("servers", e.Name(), "pg", "PG_VERSION"))
		if err != nil {
			continue
		}
		if have := major(string(b)); have != want {
			return fmt.Errorf("%w: server %s uses PostgreSQL %s, this is %s", ErrPGMajor, e.Name(), have, version)
		}
	}
	return nil
}
