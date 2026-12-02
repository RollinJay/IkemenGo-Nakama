package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/wakelock"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// State is GET /api/state: everything the dashboard shows, and no secret.
type State struct {
	Version  string `json:"version"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	TestMode bool   `json:"test_mode"`
	// Running: the supervisor runs, so servers can be started.
	Running bool                 `json:"supervisor_running"`
	DataDir string               `json:"data_dir"`
	Host    store.HostConfig     `json:"host"`
	Servers []ServerView         `json:"servers"`
	Machine MachineView          `json:"machine"`
	Creator *CreatorView         `json:"creator,omitempty"`
	Roles   Roles                `json:"roles"`
	Wizard  json.RawMessage      `json:"wizard,omitempty"`
	Auto    AutostartView        `json:"autostart"`
	Awake   wakelock.State       `json:"wake_lock"`
	UPnP    []netcheck.MapStatus `json:"upnp,omitempty"`

	// For the web UI: this computer (the first wizard step), the fork's releases page (named
	// in invite messages), whether a DuckDNS token is stored (never the token), and the last
	// update check.
	System            SystemView  `json:"system"`
	ReleasesURL       string      `json:"releases_url"`
	DuckDNSTokenSaved bool        `json:"duckdns_token_saved"`
	Update            *UpdateInfo `json:"update,omitempty"`
}

// Roles are the dashboard's role flags.
type Roles struct {
	Creator         bool `json:"creator"`          // a creator server runs here
	CreatorExternal bool `json:"creator_external"` // a list-only creator (§1.1a)
	Regional        bool `json:"regional"`         // a regional server follows a creator
	CreatorKeys     bool `json:"creator_keys"`     // the creator keys exist
}

// ServerView is one server card.
type ServerView struct {
	Config   store.ServerConfig       `json:"config"`
	Status   *supervisor.ServerStatus `json:"status,omitempty"`
	Settings *SettingsSummary         `json:"settings,omitempty"`
	Mirror   *publicinfo.MirrorState  `json:"mirror,omitempty"` // regional
	// ConsoleURL is the local Nakama console (its password only through console-password).
	ConsoleURL string `json:"console_url,omitempty"`
	Pending    bool   `json:"pending_settings"` // an update from the creator needs the volunteer's OK
	// Request is a regional server's request sent with a host code (pending, approved,
	// declined with the creator's reason, expired); nil for a server set up from an invite code.
	Request *regional.RequestState `json:"request,omitempty"`
}

// SettingsSummary is the part of a server's settings the card shows.
type SettingsSummary struct {
	Game          string `json:"game"`
	Build         string `json:"build"`
	Title         string `json:"title"`
	CreatorName   string `json:"creator_name"`
	NakamaVersion string `json:"nakama_version"`
	Digest        string `json:"settings_digest"`
	ModulesDigest string `json:"modules_digest"`
	Release       string `json:"modules_release,omitempty"`
}

// MachineView is the machine-wide components (Caddy, relay, DuckDNS).
type MachineView struct {
	Components map[supervisor.Component]supervisor.State `json:"components"`
	Errors     map[supervisor.Component]string           `json:"errors,omitempty"`
}

// CreatorView is the Keys card and the list state.
type CreatorView struct {
	Fingerprint   string                  `json:"fingerprint"`
	Roots         []string                `json:"roots"`
	Recovery      []string                `json:"recovery"`
	RecoverySaved bool                    `json:"recovery_saved"`
	LocalRoot     bool                    `json:"local_root"` // keys/root.ikkey is on this computer
	Delegation    *creator.DelegationInfo `json:"delegation,omitempty"`
	List          ListView                `json:"list"`
	// HostRequestsPending is how many hosts' requests (sent with a host code) wait for the
	// creator: the Regional hosts page's and the Dashboard's badge.
	HostRequestsPending int `json:"host_requests_pending"`
	// OpenHostCodes is how many host codes are open.
	OpenHostCodes int `json:"open_host_codes"`
}

// ListView summarizes creator/list.json.
type ListView struct {
	ListID        string   `json:"list_id"`
	Seq           int64    `json:"seq"`
	DefaultServer string   `json:"default_server"`
	URLs          []string `json:"list_urls"`
	Hosts         int      `json:"hosts"`
	PublishedAt   string   `json:"published_at,omitempty"`
	KeyChange     bool     `json:"key_change_served"` // a key-change list is served (avoid edits for a while)
	LastError     string   `json:"last_error,omitempty"`
}

// AutostartView is the autostart setting's real state.
type AutostartView struct {
	On        bool   `json:"on"`
	Mechanism string `json:"mechanism,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (s *Server) getState(r *http.Request) (any, error) {
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	st := State{Version: s.cfg.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, TestMode: store.TestMode(),
		Running: s.cfg.Live, DataDir: s.st.Root, Host: host, Servers: []ServerView{}, Awake: wakelock.Status()}
	statuses := map[string]supervisor.ServerStatus{}
	if s.cfg.Sup != nil {
		for _, x := range s.cfg.Sup.Status() {
			statuses[x.ID] = x
		}
		comps, errs := s.cfg.Sup.MachineStatus()
		st.Machine = MachineView{Components: comps, Errors: errs}
	}
	servers, err := s.st.Servers()
	if err != nil {
		return nil, err
	}
	for _, c := range servers {
		v := ServerView{Config: c, Pending: c.PendingSettings != ""}
		if x, ok := statuses[c.ID]; ok {
			v.Status = &x
		}
		if raw, gs, err := s.st.Settings(c.ID); err == nil {
			v.Settings = &SettingsSummary{Game: gs.Game, Build: gs.Build, Title: gs.Title, CreatorName: gs.CreatorName,
				NakamaVersion: gs.NakamaVersion, Digest: hostproto.SettingsDigest(raw), ModulesDigest: gs.Modules.Digest,
				Release: gs.Modules.Release}
		}
		switch c.Role {
		case store.RoleCreator:
			st.Roles.Creator = true
		case store.RoleCreatorExternal:
			st.Roles.CreatorExternal = true
		case store.RoleRegional:
			st.Roles.Regional = true
			if m, err := publicinfo.LoadMirrorState(s.st, c.ID); err == nil {
				v.Mirror = &m
			}
			if rs, ok, err := regional.LoadRequestState(s.st, c.ID); err == nil && ok {
				v.Request = &rs
			}
		}
		if c.Role != store.RoleCreatorExternal && c.Ports.NakamaConsole > 0 {
			v.ConsoleURL = "http://127.0.0.1:" + strconv.Itoa(c.Ports.NakamaConsole) + "/"
		}
		st.Servers = append(st.Servers, v)
	}
	if cv, err := s.creatorView(); err == nil && cv != nil {
		st.Creator = cv
		st.Roles.CreatorKeys = len(cv.Roots) > 0
	}
	if b, err := os.ReadFile(s.st.Path("wizard.json")); err == nil && json.Valid(b) {
		st.Wizard = b
	}
	st.Auto = s.autostartView()
	st.UPnP = s.upnp.status()
	st.System = s.systemView()
	st.ReleasesURL = ReleasesURL
	st.DuckDNSTokenSaved = duckTokenSaved(s)
	st.Update = s.lastUpdate()
	return st, nil
}

func (s *Server) creatorView() (*CreatorView, error) {
	ck, err := s.st.LoadCreatorKeys()
	if err != nil {
		return nil, err
	}
	ls, lerr := creator.LoadListState(s.st)
	if len(ck.Roots) == 0 && (lerr != nil || ls.DefaultServer == "") {
		return nil, nil
	}
	v := &CreatorView{Fingerprint: ck.Fingerprint, Roots: ck.Roots, Recovery: ck.Recovery,
		RecoverySaved: ck.RecoverySaved, LocalRoot: s.st.HasLocalRoot()}
	if v.Roots == nil {
		v.Roots = []string{}
	}
	if v.Recovery == nil {
		v.Recovery = []string{}
	}
	if d, err := creator.DelegationStatus(s.st, timeNow()); err == nil {
		v.Delegation = &d
	} else if !errors.Is(err, creator.ErrNoDelegation) && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if lerr == nil {
		v.List = ListView{ListID: ls.ListID, Seq: ls.Seq, DefaultServer: ls.DefaultServer, URLs: ls.ListURLs,
			Hosts: len(ls.Entries), KeyChange: ls.PublishedKeyChange, LastError: ls.LastError}
		if !ls.PublishedAt.IsZero() {
			v.List.PublishedAt = ls.PublishedAt.UTC().Format("2006-01-02T15:04:05Z")
		}
	}
	if n, err := creator.PendingRequests(s.st); err == nil {
		v.HostRequestsPending = n
	}
	if n, err := creator.OpenHostCodes(s.st); err == nil {
		v.OpenHostCodes = n
	}
	return v, nil
}

// autostartView asks the system at most every 30 s (the dashboard polls the state; the
// autostart setting changes only through setAutostart, which forgets the cached answer).
func (s *Server) autostartView() AutostartView {
	s.autoMu.Lock()
	defer s.autoMu.Unlock()
	if !s.autoAt.IsZero() && timeNow().Sub(s.autoAt) < 30*time.Second {
		return s.autoView
	}
	var v AutostartView
	if on, mech, err := s.cfg.OS.AutostartStatus(); err != nil {
		v.Error = err.Error()
	} else {
		v.On, v.Mechanism = on, mech
	}
	s.autoView, s.autoAt = v, timeNow()
	return v
}

func (s *Server) forgetAutostart() {
	s.autoMu.Lock()
	s.autoAt = time.Time{}
	s.autoMu.Unlock()
}
