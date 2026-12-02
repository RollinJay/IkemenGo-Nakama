package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
)

// SystemView is what the web UI's first step shows about this computer (spec §1.1 step 1),
// in GET /api/state "system".
type SystemView struct {
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	FreeBytes       uint64 `json:"free_bytes"`
	IsAdmin         bool   `json:"is_admin"` // Windows: elevated; elsewhere: root
	IsRoot          bool   `json:"is_root"`
	DataDir         string `json:"data_dir"`
	NonASCII        bool   `json:"non_ascii"` // the data folder's path has letters PostgreSQL may choke on (Windows)
	SuggestDir      string `json:"suggest_dir,omitempty"`
	SmartAppControl string `json:"smart_app_control,omitempty"` // Windows: on, evaluation, off
}

func (s *Server) systemView() SystemView {
	v := SystemView{OS: runtime.GOOS, Arch: runtime.GOARCH, DataDir: s.st.Root}
	if free, err := s.cfg.OS.DiskFree(s.st.Root); err == nil {
		v.FreeBytes = free
	}
	admin := s.cfg.OS.IsAdmin()
	v.IsAdmin = admin
	v.IsRoot = admin && runtime.GOOS != "windows"
	if runtime.GOOS == "windows" {
		v.NonASCII = !isASCII(s.st.Root)
		if v.NonASCII {
			v.SuggestDir = `C:\IkemenHost`
		}
		if sac, err := s.cfg.OS.SmartAppControl(); err == nil && sac != firewall.SACOff {
			v.SmartAppControl = string(sac)
		}
	}
	return v
}

// getServerSettings is GET /api/servers/{id}/settings: the ranking, ranked rules and ranked env
// a server runs, for the ranking editor.
func (s *Server) getServerSettings(r *http.Request) (any, error) {
	cfg, err := s.serverConfig(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	_, gs, err := s.st.Settings(cfg.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"game": gs.Game, "build": gs.Build, "title": gs.Title, "nakama_version": gs.NakamaVersion,
		"ranked_env": gs.RankedEnv}
	if len(gs.Ranking) > 0 {
		out["ranking"] = json.RawMessage(gs.Ranking)
	}
	if len(gs.RankedRules) > 0 {
		out["ranked_rules"] = json.RawMessage(gs.RankedRules)
	}
	return out, nil
}

// checkUIPort refuses a UI port the next start could not use: below 1024, above 65535, or
// already taken on this computer by another program.
func (s *Server) checkUIPort(port int) error {
	if port < 1024 || port > 65535 {
		return badRequest("the page's port must be between 1024 and 65535")
	}
	if s.cfg.Auth != nil && port == s.cfg.Auth.Port() {
		return nil
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return badRequest("port %d is already used by another program on this computer; choose another one", port)
	}
	l.Close()
	return nil
}

// UpdateInfo is the answer of the update check (POST /api/update-check, and the weekly check
// when the user turned it on).
type UpdateInfo struct {
	Current   string    `json:"current"`
	Latest    string    `json:"latest"`
	Newer     bool      `json:"newer"`
	URL       string    `json:"url"`
	CheckedAt time.Time `json:"checked_at"`
}

type updateState struct {
	mu   sync.Mutex
	last *UpdateInfo
}

// latestReleaseURL is the GitHub API address of the fork's latest release (tests replace it).
var latestReleaseURL = "https://api.github.com/repos/" + forkrel.DefaultRepo + "/releases/latest"

// checkUpdate asks GitHub once for the fork's latest release.
func (s *Server) checkUpdate(ctx context.Context) (UpdateInfo, error) {
	info := UpdateInfo{Current: s.cfg.Version, URL: ReleasesURL, CheckedAt: timeNow().UTC()}
	c := s.cfg.ForkClient
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.Do(req)
	if err != nil {
		return info, errors.New("GitHub did not answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, errors.New("GitHub answered " + resp.Status)
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil || rel.Tag == "" {
		return info, errors.New("GitHub's answer has no release tag")
	}
	info.Latest = rel.Tag
	info.Newer = newerVersion(rel.Tag, s.cfg.Version)
	s.update.mu.Lock()
	s.update.last = &info
	s.update.mu.Unlock()
	return info, nil
}

// newerVersion reports whether tag names a later version than cur (both like v1.2.3; a
// development build counts as older than any release).
func newerVersion(tag, cur string) bool {
	parse := func(v string) ([]int, bool) {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if i := strings.IndexAny(v, "-+"); i >= 0 {
			v = v[:i]
		}
		var out []int
		for _, p := range strings.Split(v, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil, false
			}
			out = append(out, n)
		}
		return out, len(out) > 0
	}
	t, ok := parse(tag)
	if !ok {
		return false
	}
	c, ok := parse(cur)
	if !ok {
		return true
	}
	for i := 0; i < len(t) || i < len(c); i++ {
		var a, b int
		if i < len(t) {
			a = t[i]
		}
		if i < len(c) {
			b = c[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

func (s *Server) postUpdateCheck(r *http.Request) (any, error) {
	return s.checkUpdate(r.Context())
}

func (s *Server) lastUpdate() *UpdateInfo {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	if s.update.last == nil {
		return nil
	}
	u := *s.update.last
	return &u
}

// updateJob is the weekly update check, only while the user has it turned on (host.json
// update_check, off by default).
type updateJob struct{ s *Server }

func (u updateJob) Name() string { return "update-check" }

func (u updateJob) Run(ctx context.Context) error {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if host, err := u.s.st.LoadHost(); err == nil && host.UpdateCheck {
			last := u.s.lastUpdate()
			if last == nil || timeNow().Sub(last.CheckedAt) > 7*24*time.Hour {
				if info, err := u.s.checkUpdate(ctx); err == nil && info.Newer {
					u.s.logf("IKEMEN Server Host %s is available (this is %s): %s", info.Latest, info.Current, info.URL)
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func duckTokenSaved(s *Server) bool {
	_, err := s.st.DuckDNSToken()
	return err == nil
}
