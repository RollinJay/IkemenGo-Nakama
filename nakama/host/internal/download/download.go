// Package download fetches files pinned by sha256 and unpacks archives without letting an
// entry escape the destination folder (spec §2.4.4).
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
)

// Kind is an archive format.
type Kind string

// Archive formats of the downloads manifest (§3.8).
const (
	TarGz  Kind = "tar.gz"
	Zip    Kind = "zip"
	JarTxz Kind = "jar+txz" // a Java jar (zip) holding one .txz (tar.xz): zonky's PostgreSQL
)

// MaxDownload caps a single download.
const MaxDownload = 2 << 30

// ErrChecksum is returned when a file's sha256 differs from the expected one.
var ErrChecksum = errors.New("download: sha256 mismatch")

func normalizeSHA(s string) (string, error) {
	s = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "sha256:"))
	if b, err := hex.DecodeString(s); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("download: %q is not a sha256 hex digest", s)
	}
	return s, nil
}

// File downloads url to dest. The data goes to a temporary file next to dest and is renamed
// into place only when its sha256 equals wantSHA256 (hex, optionally "sha256:"-prefixed); on a
// mismatch the temporary file is deleted and the error wraps ErrChecksum. progress, when not
// nil, is called with the bytes done and the total (-1 when unknown). c nil means a plain
// client; the caller's ctx bounds the whole transfer.
func File(ctx context.Context, c *http.Client, url, wantSHA256 string, dest string, progress func(done, total int64)) error {
	want, err := normalizeSHA(wantSHA256)
	if err != nil {
		return err
	}
	if c == nil {
		c = &http.Client{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return safehttp.RedactURL(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: %s: %s", safehttp.StripQueries(url), resp.Status)
	}
	total := resp.ContentLength
	if total > MaxDownload {
		return fmt.Errorf("download: %s: %d bytes is too large", safehttp.StripQueries(url), total)
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dest)+".part-*")
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	pw := &progressWriter{total: total, fn: progress}
	n, err := io.Copy(io.MultiWriter(tmp, h, pw), io.LimitReader(resp.Body, MaxDownload+1))
	if err != nil {
		return fmt.Errorf("download: %s: %w", safehttp.StripQueries(url), safehttp.RedactURL(err))
	}
	if n > MaxDownload {
		return fmt.Errorf("download: %s: too large", safehttp.StripQueries(url))
	}
	if total >= 0 && n != total {
		return fmt.Errorf("download: %s: got %d of %d bytes", safehttp.StripQueries(url), n, total)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%w for %s: got %s, want %s", ErrChecksum, safehttp.StripQueries(url), got, want)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	ok = true
	return nil
}

type progressWriter struct {
	done, total int64
	fn          func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.fn != nil {
		p.fn(p.done, p.total)
	}
	return len(b), nil
}

// CheckFile returns nil when the file at path has the given sha256, or an error wrapping
// ErrChecksum (or the open error).
func CheckFile(path, wantSHA256 string) error {
	want, err := normalizeSHA(wantSHA256)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%w for %s: got %s, want %s", ErrChecksum, filepath.Base(path), got, want)
	}
	return nil
}
