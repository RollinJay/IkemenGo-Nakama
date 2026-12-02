package download

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ulikunitz/xz"
)

// Limits for one archive.
const (
	maxEntries    = 200_000
	maxTotalBytes = 4 << 30
	maxFileBytes  = 2 << 30
	maxLinkTarget = 4096
)

// copyLinks makes Extract copy the file a symbolic link names instead of creating the link.
// On Windows links need privileges and Lstat may not report them (seen under Wine), so the
// archives Windows hosts unpack get plain copies; links to folders are refused there. The
// copies are made after every entry is unpacked, so a link may come before the file it names.
var copyLinks = runtime.GOOS == "windows"

// ErrUnsafeArchive is returned (wrapped) for an entry that would land outside the destination
// folder: an absolute path, a ".." element, a drive or stream name, or a link leading out.
var ErrUnsafeArchive = errors.New("download: unsafe archive entry")

// Extract unpacks archive into destDir (created if missing). Entries with absolute paths, ".."
// elements, Windows drive or stream names, device files, links pointing outside destDir, and
// entries written through a symbolic link are refused. On an error destDir may hold a partial
// result: callers extract into a fresh folder and remove it on failure.
func Extract(archive string, kind Kind, destDir string) error {
	root, err := filepath.Abs(destDir)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	x := &extractor{root: root}
	switch kind {
	case TarGz:
		f, err := os.Open(archive)
		if err != nil {
			return fmt.Errorf("download: %w", err)
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("download: %s: %w", filepath.Base(archive), err)
		}
		defer gz.Close()
		err = x.tar(gz)
		if err != nil {
			return err
		}
	case Zip:
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return fmt.Errorf("download: %s: %w", filepath.Base(archive), err)
		}
		defer zr.Close()
		if err := x.zip(&zr.Reader); err != nil {
			return err
		}
	case JarTxz:
		if err := x.jarTxz(archive); err != nil {
			return err
		}
	default:
		return fmt.Errorf("download: unknown archive kind %q", kind)
	}
	if err := x.copyPending(); err != nil {
		return err
	}
	return x.checkLinks()
}

type extractor struct {
	root    string
	entries int
	total   int64
	links   []string      // symlinks created, checked again at the end
	pending []pendingCopy // links to copy once everything is unpacked (copyLinks)
}

// pendingCopy is a symbolic link that copyLinks turns into a copy of the file it names.
type pendingCopy struct{ rel, src string }

// dropPending forgets a pending link copy at rel: a later entry with the same name wins.
func (x *extractor) dropPending(rel string) {
	x.pending = slices.DeleteFunc(x.pending, func(p pendingCopy) bool { return p.rel == rel })
}

// copyPending makes the link copies, in passes so that a link to another link works too.
func (x *extractor) copyPending() error {
	todo := x.pending
	x.pending = nil
	for len(todo) > 0 {
		var rest []pendingCopy
		for _, p := range todo {
			st, err := x.target(p.src)
			if err != nil {
				return err
			}
			if fi, err := os.Lstat(st); err != nil || !fi.Mode().IsRegular() {
				rest = append(rest, p)
				continue
			}
			if err := x.copyFrom(p.rel, p.src, "link"); err != nil {
				return err
			}
		}
		if len(rest) == len(todo) {
			return fmt.Errorf("%w: link %q -> %q: target is not an extracted file", ErrUnsafeArchive, rest[0].rel, rest[0].src)
		}
		todo = rest
	}
	return nil
}

// entryPath validates an archive entry name and returns its slash-cleaned relative form.
func entryPath(name string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	bad := func(why string) (string, error) {
		return "", fmt.Errorf("%w: %q: %s", ErrUnsafeArchive, name, why)
	}
	switch {
	case n == "" || strings.ContainsRune(n, 0):
		return bad("empty or NUL in name")
	case strings.HasPrefix(n, "/"):
		return bad("absolute path")
	case strings.ContainsRune(n, ':'):
		return bad("drive or stream name")
	}
	for _, el := range strings.Split(n, "/") {
		if el == ".." {
			return bad(`".." element`)
		}
	}
	clean := path.Clean(n)
	if clean == "." {
		return "", nil
	}
	return clean, nil
}

// target returns the absolute path for rel and checks that no existing folder on the way is a
// symbolic link, so nothing is written through a link.
func (x *extractor) target(rel string) (string, error) {
	p := x.root
	els := strings.Split(rel, "/")
	for _, el := range els[:len(els)-1] {
		p = filepath.Join(p, el)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("download: %w", err)
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %q goes through a symbolic link", ErrUnsafeArchive, rel)
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("%w: %q: a parent is not a folder", ErrUnsafeArchive, rel)
		}
	}
	return filepath.Join(x.root, filepath.FromSlash(rel)), nil
}

func (x *extractor) count() error {
	x.entries++
	if x.entries > maxEntries {
		return fmt.Errorf("download: archive has more than %d entries", maxEntries)
	}
	return nil
}

func (x *extractor) mkdir(rel string) error {
	if rel == "" {
		return nil
	}
	x.dropPending(rel)
	t, err := x.target(rel)
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(t); err == nil {
		if fi.IsDir() {
			return nil
		}
		return fmt.Errorf("%w: %q exists and is not a folder", ErrUnsafeArchive, rel)
	}
	return os.MkdirAll(t, 0o755)
}

func (x *extractor) file(rel string, r io.Reader, executable bool) error {
	if rel == "" {
		return fmt.Errorf("%w: file entry without a name", ErrUnsafeArchive)
	}
	x.dropPending(rel)
	t, err := x.target(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if fi, err := os.Lstat(t); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("%w: %q is already a folder", ErrUnsafeArchive, rel)
		}
		os.Remove(t) // never write through an earlier entry's symlink
	}
	mode := os.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	f, err := os.OpenFile(t, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxFileBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download: %s: %w", rel, err)
	}
	x.total += n
	if n > maxFileBytes || x.total > maxTotalBytes {
		return fmt.Errorf("download: archive unpacks to too much data")
	}
	return nil
}

func (x *extractor) symlink(rel, linkname string) error {
	if rel == "" {
		return fmt.Errorf("%w: link entry without a name", ErrUnsafeArchive)
	}
	l := strings.ReplaceAll(linkname, `\`, "/")
	if l == "" || strings.HasPrefix(l, "/") || strings.ContainsAny(l, ":\x00") {
		return fmt.Errorf("%w: link %q -> %q", ErrUnsafeArchive, rel, linkname)
	}
	dest := path.Join(path.Dir(rel), l)
	if dest == ".." || strings.HasPrefix(dest, "../") {
		return fmt.Errorf("%w: link %q -> %q leaves the folder", ErrUnsafeArchive, rel, linkname)
	}
	if copyLinks {
		if _, err := x.target(rel); err != nil {
			return err
		}
		x.dropPending(rel)
		x.pending = append(x.pending, pendingCopy{rel: rel, src: dest})
		return nil
	}
	t, err := x.target(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if fi, err := os.Lstat(t); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("%w: %q is already a folder", ErrUnsafeArchive, rel)
		}
		os.Remove(t)
	}
	if err := os.Symlink(filepath.FromSlash(l), t); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	x.links = append(x.links, t)
	return nil
}

// hardlink copies an already extracted regular file (no hard links are made).
func (x *extractor) hardlink(rel, linkname string) error {
	src, err := entryPath(linkname)
	if err != nil || src == "" {
		return fmt.Errorf("%w: hard link %q -> %q", ErrUnsafeArchive, rel, linkname)
	}
	return x.copyFrom(rel, src, "hard link")
}

// copyFrom writes rel as a copy of the already extracted regular file src (both relative to
// the root, src already checked to stay inside).
func (x *extractor) copyFrom(rel, src, what string) error {
	st, err := x.target(src)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(st)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s %q -> %q: target is not an extracted file", ErrUnsafeArchive, what, rel, src)
	}
	f, err := os.Open(st)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer f.Close()
	return x.file(rel, f, fi.Mode()&0o111 != 0)
}

// checkLinks resolves every symlink made and refuses any that leads outside the root (for
// example through a chain of links that each looked harmless on its own). A link whose target
// does not exist is removed: its text may look inside while a link it passes through leads
// out (l -> "a/../x" with a -> "."), and the missing target could appear there later.
func (x *extractor) checkLinks() error {
	if len(x.links) == 0 {
		return nil
	}
	root, err := filepath.EvalSymlinks(x.root)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	for _, l := range x.links {
		r, err := filepath.EvalSymlinks(l)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Remove(l); err != nil {
				return fmt.Errorf("download: %w", err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrUnsafeArchive, filepath.Base(l), err)
		}
		if rel, err := filepath.Rel(root, r); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: link %s leads outside the folder", ErrUnsafeArchive, filepath.Base(l))
		}
	}
	return nil
}

func (x *extractor) tar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("download: tar: %w", err)
		}
		if err := x.count(); err != nil {
			return err
		}
		rel, err := entryPath(h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = x.mkdir(rel)
		case tar.TypeReg, tar.TypeRegA:
			err = x.file(rel, tr, h.Mode&0o111 != 0)
		case tar.TypeSymlink:
			err = x.symlink(rel, h.Linkname)
		case tar.TypeLink:
			err = x.hardlink(rel, h.Linkname)
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			// handled by archive/tar
		default:
			err = fmt.Errorf("%w: %q has unsupported type %q", ErrUnsafeArchive, h.Name, h.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) zip(zr *zip.Reader) error {
	for _, f := range zr.File {
		if err := x.count(); err != nil {
			return err
		}
		rel, err := entryPath(f.Name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		switch {
		case mode.IsDir() || strings.HasSuffix(f.Name, "/"):
			err = x.mkdir(rel)
		case mode&fs.ModeSymlink != 0:
			err = x.zipLink(f, rel)
		case mode.IsRegular():
			err = x.zipFile(f, rel)
		default:
			err = fmt.Errorf("%w: %q has an unsupported type", ErrUnsafeArchive, f.Name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (x *extractor) zipFile(f *zip.File, rel string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("download: %s: %w", f.Name, err)
	}
	defer rc.Close()
	return x.file(rel, rc, f.Mode()&0o111 != 0)
}

func (x *extractor) zipLink(f *zip.File, rel string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("download: %s: %w", f.Name, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxLinkTarget+1))
	if err != nil || len(b) > maxLinkTarget {
		return fmt.Errorf("%w: link %q", ErrUnsafeArchive, f.Name)
	}
	return x.symlink(rel, string(b))
}

// jarTxz unpacks the single .txz entry of a zonky jar.
func (x *extractor) jarTxz(archive string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("download: %s: %w", filepath.Base(archive), err)
	}
	defer zr.Close()
	var txz *zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".txz") && f.Mode().IsRegular() {
			if txz != nil {
				return fmt.Errorf("download: %s holds more than one .txz", filepath.Base(archive))
			}
			txz = f
		}
	}
	if txz == nil {
		return fmt.Errorf("download: %s holds no .txz", filepath.Base(archive))
	}
	rc, err := txz.Open()
	if err != nil {
		return fmt.Errorf("download: %s: %w", txz.Name, err)
	}
	defer rc.Close()
	xr, err := xz.NewReader(rc)
	if err != nil {
		return fmt.Errorf("download: %s: %w", txz.Name, err)
	}
	return x.tar(xr)
}
