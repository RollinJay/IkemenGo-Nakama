package supervisor

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/pg"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// backupZip writes backups/<id>-<date>.zip (0600) with servers/<id>/pg/, settings.json and
// server.json. The server must be stopped. A second backup on the same day gets a -2, -3...
// suffix; nothing is overwritten.
func backupZip(st *store.Store, id string, now time.Time) (string, error) {
	dir := st.Path("backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := id + "-" + now.Format("2006-01-02")
	var (
		f    *os.File
		path string
		err  error
	)
	for i := 1; i < 1000; i++ {
		name := base + ".zip"
		if i > 1 {
			name = fmt.Sprintf("%s-%d.zip", base, i)
		}
		path = filepath.Join(dir, name)
		f, err = os.OpenFile(path+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, serr := os.Stat(path); serr == nil {
			f.Close()
			os.Remove(path + ".part")
			continue
		}
		break
	}
	if f == nil {
		return "", errors.New("supervisor: too many backups today")
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(path + ".part")
		}
	}()
	zw := zip.NewWriter(f)
	serverDir := st.Path("servers", id)
	add := func(abs, name string, fi fs.FileInfo) error {
		h, err := zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
		h.Name, h.Method = filepath.ToSlash(name), zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		src, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(w, src)
		return err
	}
	for _, name := range []string{"server.json", "settings.json"} {
		abs := filepath.Join(serverDir, name)
		fi, err := os.Stat(abs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := add(abs, name, fi); err != nil {
			return "", err
		}
	}
	pgDir := filepath.Join(serverDir, "pg")
	// A postmaster.pid whose process is gone (a power cut) is stale: PostgreSQL itself
	// ignores it at the next start, so it does not stop a backup either.
	if _, err := os.Stat(filepath.Join(pgDir, "postmaster.pid")); err == nil {
		if pid := (pg.Instance{DataDir: pgDir}).PostmasterPID(); pid == 0 || alive(pid) {
			return "", errors.New("supervisor: PostgreSQL still runs (postmaster.pid exists)")
		}
	}
	err = filepath.WalkDir(pgDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(serverDir, p)
		if err != nil {
			return err
		}
		return add(p, rel, fi)
	})
	if err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(path+".part", path); err != nil {
		return "", err
	}
	ok = true
	return path, nil
}
