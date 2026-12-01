package gamefolder

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/download"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
)

// githubAPI is GitHub's API base (a variable for tests).
var githubAPI = "https://api.github.com"

// Platforms of a fork release.
var Platforms = []string{"windows", "linux", "macos", "android", "ios"}

// desktopPlatforms are the ones whose zips unpack into the game folder.
var desktopPlatforms = []string{"windows", "linux", "macos"}

// ForkAsset is one release file, with the sha256 from the release's signed SHA256SUMS.txt.
type ForkAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ForkRelease is a fork release whose sums are signed by the fork release key. Assets maps
// "windows", "linux", "macos", "android" and "ios" to their files; assets missing from the
// signed sums are left out.
type ForkRelease struct {
	Repo, Tag string
	Commit    string
	Assets    map[string]ForkAsset
}

var assetRe = regexp.MustCompile(`^Ikemen_GO-[A-Za-z0-9._-]+-(windows|linux|macos|android)\.zip$|^Ikemen_GO-[A-Za-z0-9._-]+-(ios)\.ipa$`)

// FetchForkRelease looks up a release of the fork repo (tag "" = the latest tagged release)
// through the GitHub API and its signed SHA256SUMS.txt (forkrel.Fetch: an unsigned or
// mismatching release is refused). c must be a plain client (GitHub's downloads redirect); nil
// means a default one.
func FetchForkRelease(ctx context.Context, c *http.Client, repo, tag string) (ForkRelease, error) {
	if repo == "" {
		repo = forkrel.DefaultRepo
	}
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	u := githubAPI + "/repos/" + repo + "/releases/latest"
	if tag != "" {
		u = githubAPI + "/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ForkRelease{}, safehttp.RedactURL(err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ikemen-host")
	resp, err := c.Do(req)
	if err != nil {
		return ForkRelease{}, safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ForkRelease{}, fmt.Errorf("gamefolder: release %s %s: GitHub answered %s", repo, tag, resp.Status)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return ForkRelease{}, fmt.Errorf("gamefolder: release: %w", err)
	}
	if tag != "" && rel.TagName != tag {
		return ForkRelease{}, fmt.Errorf("gamefolder: GitHub returned release %q for %q", rel.TagName, tag)
	}
	sums, err := forkrel.Fetch(ctx, c, repo, rel.TagName)
	if err != nil {
		return ForkRelease{}, err
	}
	out := ForkRelease{Repo: repo, Tag: rel.TagName, Commit: sums.Commit, Assets: map[string]ForkAsset{}}
	for _, a := range rel.Assets {
		m := assetRe.FindStringSubmatch(a.Name)
		if m == nil {
			continue
		}
		plat := m[1] + m[2]
		sha, ok := sums.Files[a.Name]
		if !ok {
			continue // not covered by the signature
		}
		out.Assets[plat] = ForkAsset{Name: a.Name, URL: forkrel.AssetURL(repo, rel.TagName, a.Name), SHA256: sha, Size: a.Size}
	}
	return out, nil
}

// Engine install modes.
const (
	InstallNew        = "new"         // a new game folder from the release zips
	InstallUpdate     = "update"      // replace the engine files of an existing folder (backed up first)
	InstallPlanUpdate = "plan-update" // list the files an update would replace; writes nothing to dir
)

// isEngineFile tells whether a path (relative, "/" separators) is part of the engine that an
// update replaces: the programs and their libraries, the macOS app, and external/script/*.lua.
func isEngineFile(rel string) bool {
	top, rest, _ := strings.Cut(rel, "/")
	switch {
	case rest == "" && slices.ContainsFunc(engineBinaries, func(b struct{ name, platform string }) bool { return b.name == top }):
		return true
	case rest == "" && top == "Ikemen_GO.desktop":
		return true
	case top == "lib" || top == "I.K.E.M.E.N-Go.app":
		return true
	case top == "external" && strings.HasPrefix(rest, "script/") && !strings.Contains(strings.TrimPrefix(rest, "script/"), "/") && strings.HasSuffix(rest, ".lua"):
		return true
	}
	return false
}

// InstallEngine downloads the release's files for platforms (each checked against the signed
// sha256) and, with mode "new", unpacks the desktop zips side by side into dir (which must be
// missing or empty) and keeps the Android zip and iOS ipa in <dir>-mobile/ next to it; with
// mode "update", backs up the engine files of dir it will replace (programs, lib/, the macOS
// app, external/script/*.lua) into backupDir/<date>-<folder>.zip, then replaces them; with
// "plan-update", only returns what "update" would write. It returns the files written (paths
// relative to dir; mobile files as absolute paths). c must be a plain client.
func InstallEngine(ctx context.Context, c *http.Client, rel ForkRelease, platforms []string, dir string, mode string, backupDir string) ([]string, error) {
	if mode != InstallNew && mode != InstallUpdate && mode != InstallPlanUpdate {
		return nil, fmt.Errorf("gamefolder: unknown install mode %q", mode)
	}
	if len(platforms) == 0 {
		return nil, errors.New("gamefolder: no platform chosen")
	}
	for _, p := range platforms {
		if _, ok := rel.Assets[p]; !ok {
			return nil, fmt.Errorf("gamefolder: the release has no signed %s file", p)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	switch mode {
	case InstallNew:
		if ents, err := os.ReadDir(abs); err == nil && len(ents) > 0 {
			return nil, fmt.Errorf("gamefolder: %s is not empty", abs)
		}
	default:
		if _, err := os.Stat(filepath.Join(abs, "data")); err != nil {
			return nil, fmt.Errorf("gamefolder: %s is not a game folder", abs)
		}
		if mode == InstallUpdate && backupDir == "" {
			return nil, errors.New("gamefolder: an update needs a backup folder")
		}
	}
	if c == nil {
		c = &http.Client{}
	}
	parent := filepath.Dir(abs)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(parent, ".ikemen-engine-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	var written []string
	staged := map[string]string{} // rel path -> staged file (update)
	for _, p := range platforms {
		a := rel.Assets[p]
		archive := filepath.Join(work, a.Name)
		if err := download.File(ctx, c, a.URL, a.SHA256, archive, nil); err != nil {
			return nil, err
		}
		if !slices.Contains(desktopPlatforms, p) {
			if mode != InstallNew {
				continue
			}
			mobile := abs + "-mobile"
			if err := os.MkdirAll(mobile, 0o755); err != nil {
				return nil, err
			}
			dst := filepath.Join(mobile, a.Name)
			if err := copyFile(archive, dst, 0o644); err != nil {
				return nil, err
			}
			written = append(written, dst)
			continue
		}
		if mode == InstallNew {
			if err := download.Extract(archive, download.Zip, abs); err != nil {
				return nil, err
			}
			continue
		}
		x := filepath.Join(work, "x-"+p)
		if err := download.Extract(archive, download.Zip, x); err != nil {
			return nil, err
		}
		err := filepath.WalkDir(x, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			r, _ := filepath.Rel(x, path)
			r = filepath.ToSlash(r)
			if isEngineFile(r) {
				staged[r] = path
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if mode == InstallNew {
		err := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			r, _ := filepath.Rel(abs, path)
			written = append(written, filepath.ToSlash(r))
			return nil
		})
		sort.Strings(written)
		return written, err
	}
	for r := range staged {
		written = append(written, r)
	}
	sort.Strings(written)
	if mode == InstallPlanUpdate {
		return written, nil
	}
	if err := backupFiles(abs, written, filepath.Join(backupDir, time.Now().Format("20060102-150405")+"-"+filepath.Base(abs)+".zip")); err != nil {
		return nil, err
	}
	for _, r := range written {
		src := staged[r]
		fi, err := os.Stat(src)
		if err != nil {
			return nil, err
		}
		dst := filepath.Join(abs, filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := copyFile(src, dst, fi.Mode().Perm()); err != nil {
			return nil, err
		}
	}
	return written, nil
}

// backupFiles zips the existing ones of files (relative to dir) into out.
func backupFiles(dir string, files []string, out string) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("gamefolder: backup: %w", err)
	}
	zw := zip.NewWriter(f)
	for _, r := range files {
		src := filepath.Join(dir, filepath.FromSlash(r))
		fi, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.Mode().IsRegular()) {
			continue
		}
		if err != nil {
			zw.Close()
			f.Close()
			return err
		}
		h, _ := zip.FileInfoHeader(fi)
		h.Name, h.Method = r, zip.Deflate
		w, err := zw.CreateHeader(h)
		if err == nil {
			var in *os.File
			if in, err = os.Open(src); err == nil {
				_, err = io.Copy(w, in)
				in.Close()
			}
		}
		if err != nil {
			zw.Close()
			f.Close()
			return fmt.Errorf("gamefolder: backup: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// copyFile copies src to dst through a temporary file and a rename.
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, in); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), dst); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}
