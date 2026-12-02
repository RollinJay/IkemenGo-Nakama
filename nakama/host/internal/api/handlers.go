package api

import (
	"bytes"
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
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// ---- programs ----

// ProgramView is one row of the Programs card: installed versus the manifest.
type ProgramView struct {
	Program   string           `json:"program"`
	Installed store.ProgramRef `json:"installed"`
	Default   string           `json:"default"`
	License   string           `json:"license"`
	Home      string           `json:"home"`
	Update    bool             `json:"update_available"`
	Pending   bool             `json:"pending_swap"` // a downloaded update waits for the servers to stop
	// The default version's download for this computer.
	URL  string `json:"url,omitempty"`
	Size int64  `json:"size,omitempty"`
}

func (s *Server) programsList(r *http.Request) (any, error) {
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	man := programs.Embedded()
	out := []ProgramView{}
	for _, p := range programs.All {
		info := man.Programs[p]
		ref := host.Programs[string(p)]
		out = append(out, ProgramView{Program: string(p), Installed: ref, Default: info.Default, License: info.License,
			Home: info.Home, Update: ref.Source == "download" && ref.Version != "" && ref.Version != info.Default,
			Pending: fileExists(programs.Dir(s.st, p) + ".new")})
		if as, err := man.Asset(p, "", runtime.GOOS, runtime.GOARCH); err == nil {
			out[len(out)-1].URL, out[len(out)-1].Size = as.URL, as.Size
		}
	}
	return out, nil
}

func parsePrograms(name string) ([]programs.Program, error) {
	if name == "" || name == "all" {
		return programs.All, nil
	}
	for _, p := range programs.All {
		if string(p) == name {
			return []programs.Program{p}, nil
		}
	}
	return nil, badRequest("unknown program %q (nakama, postgresql, caddy or all)", name)
}

// programsInstall is POST /api/programs/install {program, version}: downloads (sha256
// checked) and, for an update, stops the servers, swaps the version-free folder and starts
// them again.
func (s *Server) programsInstall(r *http.Request) (any, error) {
	var in struct {
		Program string `json:"program"`
		Version string `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	list, err := parsePrograms(in.Program)
	if err != nil {
		return nil, err
	}
	if in.Version != "" && len(list) != 1 {
		return nil, badRequest("a version needs one program")
	}
	ctx, cancel := ctxFor(r, 30*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	inst := s.installer()
	var swaps []programs.Program
	out := map[string]store.ProgramRef{}
	for _, p := range list {
		ref, err := inst.Install(ctx, p, in.Version)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out[string(p)] = ref
		if fileExists(programs.Dir(s.st, p) + ".new") {
			swaps = append(swaps, p)
		}
	}
	pending := false
	if len(swaps) > 0 {
		if err := s.withServersStopped(ctx, func() error {
			for _, p := range swaps {
				if err := inst.Swap(p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			// A program in use (Caddy on Windows) cannot be swapped now; the next start does it.
			s.logf("programs: the update waits for the next start: %v", err)
			pending = true
		}
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	for p, ref := range out {
		if !pending || !fileExists(programs.Dir(s.st, programs.Program(p))+".new") {
			host.Programs[p] = ref
		}
	}
	if err := s.st.SaveHost(host); err != nil {
		return nil, err
	}
	res := map[string]any{"installed": out, "pending": pending}
	if pending {
		res["note"] = "downloaded; the update is put in place when ikemen-host starts next"
	}
	return res, nil
}

// FinishPendingSwaps puts downloaded program updates (programs/<p>.new) in place before the
// supervisor starts anything, and records their versions in host.json.
func FinishPendingSwaps(st *store.Store) error {
	host, err := st.LoadHost()
	if err != nil {
		return err
	}
	inst := &programs.Installer{St: st}
	changed := false
	var errs []error
	for _, p := range programs.All {
		dir := programs.Dir(st, p)
		if !fileExists(dir + ".new") {
			continue
		}
		if err := inst.Swap(p); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "VERSION"))
		if ref := host.Programs[string(p)]; err == nil && ref.Source == "download" {
			ref.Version = strings.TrimSpace(string(b))
			ref.Path = programs.Path(st, p, runtime.GOOS)
			host.Programs[string(p)] = ref
			changed = true
		}
	}
	if changed {
		if err := st.SaveHost(host); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// withServersStopped stops the running servers and Caddy's users, runs f, and starts the
// servers that ran again.
func (s *Server) withServersStopped(ctx context.Context, f func() error) error {
	var running []string
	if s.cfg.Live && s.cfg.Sup != nil {
		for _, x := range s.cfg.Sup.Status() {
			if x.Components[supervisor.Nakama] == supervisor.Running || x.Components[supervisor.Postgres] == supervisor.Running {
				running = append(running, x.ID)
			}
		}
		for _, id := range running {
			if err := s.cfg.Sup.StopServer(id); err != nil {
				return err
			}
		}
	}
	ferr := f()
	var errs []error
	for _, id := range running {
		if err := s.cfg.Sup.StartServer(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
		}
	}
	if ferr != nil {
		return ferr
	}
	if s.cfg.Live && s.cfg.Sup != nil {
		s.cfg.Sup.ReloadCaddy()
	}
	return errors.Join(errs...)
}

// programsUse is POST /api/programs/use {program, path}: a copy already on this computer.
func (s *Server) programsUse(r *http.Request) (any, error) {
	var in struct {
		Program string `json:"program"`
		Path    string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	list, err := parsePrograms(in.Program)
	if err != nil || len(list) != 1 {
		return nil, badRequest("name one program")
	}
	if !filepath.IsAbs(in.Path) {
		return nil, badRequest("the path must be absolute")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ref, found, err := s.installer().UseExisting(list[0], in.Path)
	if err != nil {
		return nil, err
	}
	warn := ""
	if def := programs.Embedded().Default(list[0]); found != def {
		warn = fmt.Sprintf("version %s; the manifest's is %s", found, def)
		if list[0] == programs.Nakama {
			if id, err := s.creatorServer(); err == nil {
				if _, gs, err := s.st.Settings(id); err == nil && gs.NakamaVersion != found {
					return nil, badRequest("this game's servers run Nakama %s; that copy is %s", gs.NakamaVersion, found)
				}
			}
		}
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	host.Programs[string(list[0])] = ref
	if err := s.st.SaveHost(host); err != nil {
		return nil, err
	}
	return map[string]any{"installed": ref, "version": found, "warning": warn}, nil
}

// ---- servers ----

func (s *Server) setEnabled(id string, on bool) error {
	c, err := s.st.LoadServer(id)
	if err != nil {
		return err
	}
	if c.Enabled == on {
		return nil
	}
	c.Enabled = on
	return s.st.SaveServer(c)
}

// serverAction is POST /api/servers/{id}/start|stop|restart|backup|console-password.
func (s *Server) serverAction(r *http.Request) (any, error) {
	id, action := r.PathValue("id"), r.PathValue("action")
	cfg, err := s.serverConfig(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 10*time.Minute)
	defer cancel()
	switch action {
	case "start":
		if cfg.Role == store.RoleCreatorExternal {
			return nil, badRequest("ikemen-host does not run a list-only server")
		}
		if err := s.setEnabled(id, true); err != nil {
			return nil, err
		}
		if !s.cfg.Live {
			return map[string]any{"ok": true, "note": "it starts when the supervisor runs (ikemen-host run)"}, nil
		}
		if err := SyncBundle(s.st, id); err != nil {
			return nil, err
		}
		if err := s.cfg.Sup.StartServer(ctx, id); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "stop":
		if err := s.setEnabled(id, false); err != nil {
			return nil, err
		}
		if s.cfg.Live {
			if err := s.cfg.Sup.StopServer(id); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil
	case "restart":
		if !s.cfg.Live {
			return nil, errNotLive
		}
		if err := SyncBundle(s.st, id); err != nil {
			return nil, err
		}
		if err := s.cfg.Sup.RestartServer(ctx, id); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "backup":
		if cfg.Role == store.RoleCreatorExternal {
			return nil, badRequest("a list-only server's data is not here")
		}
		p, err := s.cfg.Sup.Backup(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "path": p}, nil
	case "console-password":
		if cfg.Role == store.RoleCreatorExternal {
			return nil, badRequest("a list-only server's console is not here")
		}
		x, err := s.st.Secrets(id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"username": "operator", "password": x.ConsolePassword,
			"url": "http://127.0.0.1:" + strconv.Itoa(cfg.Ports.NakamaConsole) + "/"}, nil
	}
	return nil, errf(http.StatusNotFound, "no_action", "unknown server action %q", action)
}

var logComponents = map[string]supervisor.Component{"postgres": supervisor.Postgres, "nakama": supervisor.Nakama,
	"caddy": supervisor.Caddy, "relay": supervisor.Relay, "ddns": supervisor.DDNS, "supervisor": supervisor.SupervisorLog}

// serverLogs is GET /api/servers/{id}/logs?component=&n=: the last n lines (default 500).
func (s *Server) serverLogs(r *http.Request) (any, error) {
	id := r.PathValue("id")
	cname := r.URL.Query().Get("component")
	comp, ok := logComponents[cname]
	if !ok && cname != HostLogComponent {
		return nil, badRequest("component is postgres, nakama, caddy, relay, ddns, supervisor or host")
	}
	if comp == supervisor.Postgres || comp == supervisor.Nakama {
		if _, err := s.serverConfig(id); err != nil {
			return nil, err
		}
	}
	n := 500
	if v := r.URL.Query().Get("n"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 || n > 5000 {
			return nil, badRequest("n is 1-5000")
		}
	}
	var lines []string
	if cname == HostLogComponent {
		lines = s.hostLogTail(n)
	} else {
		lines = s.cfg.Sup.LogTail(id, comp, n)
	}
	if lines == nil {
		lines = []string{}
	}
	return map[string]any{"lines": lines}, nil
}

// ---- ranking ----

// modulesDirFor is the folder whose modules a server runs ("" for the embedded modules when
// no server is named or its modules are not deployed yet).
func (s *Server) modulesDirFor(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	cfg, err := s.serverConfig(id)
	if err != nil {
		return "", err
	}
	dir := publicinfo.ModulesDir(s.st, cfg)
	if !fileExists(filepath.Join(dir, "ikemen_ranking.lua")) {
		return "", nil
	}
	return dir, nil
}

func (s *Server) rankingDescribe(r *http.Request) (any, error) {
	dir, err := s.modulesDirFor(r.URL.Query().Get("server"))
	if err != nil {
		return nil, err
	}
	if dir == "" {
		tmp, err := s.writeEmbeddedModules()
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		dir = tmp
	}
	b, err := rankcheck.Describe(dir)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

type rankingBody struct {
	Server      string            `json:"server"`
	Ranking     json.RawMessage   `json:"ranking"`
	RankedRules json.RawMessage   `json:"ranked_rules"`
	RankedEnv   map[string]string `json:"ranked_env,omitempty"`
	Publish     bool              `json:"publish"`
}

func (s *Server) rankingCheck(r *http.Request) (any, error) {
	var in rankingBody
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	dir, err := s.modulesDirFor(in.Server)
	if err != nil {
		return nil, err
	}
	problems, lines, err := s.checkRanking(dir, in.Ranking, in.RankedRules, in.RankedEnv)
	if err != nil {
		return nil, badRequest("%v", err)
	}
	return map[string]any{"ok": len(problems) == 0, "problems": nonNil(problems), "lines": nonNil(lines)}, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// rankingSave is POST /api/ranking/save {server, ranking, ranked_rules, ranked_env, publish}
// (spec §1.5): the creator's server only. The settings are saved, then (with publish) a new
// list goes out so regional hosts follow, then Nakama restarts.
func (s *Server) rankingSave(r *http.Request) (any, error) {
	var in rankingBody
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	cfg, err := s.serverConfig(in.Server)
	if err != nil {
		return nil, err
	}
	if cfg.Role != store.RoleCreator {
		return nil, badRequest("ranking is edited on the creator's own server (a list-only creator re-imports from its server)")
	}
	ctx, cancel := ctxFor(r, 10*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	raw, gs, err := s.st.Settings(cfg.ID)
	if err != nil {
		return nil, err
	}
	dir, err := s.modulesDirFor(cfg.ID)
	if err != nil {
		return nil, err
	}
	env := gs.RankedEnv
	if in.RankedEnv != nil {
		env = in.RankedEnv
	}
	problems, lines, err := s.checkRanking(dir, in.Ranking, in.RankedRules, env)
	if err != nil {
		return nil, badRequest("%v", err)
	}
	if len(problems) > 0 {
		return nil, &Error{Status: http.StatusBadRequest, Code: "ranking_problems", Detail: strings.Join(problems, "; ")}
	}
	if gs.Ranking, err = compactObject(in.Ranking); err != nil {
		return nil, badRequest("ranking: %v", err)
	}
	if gs.RankedRules, err = compactObject(in.RankedRules); err != nil {
		return nil, badRequest("ranked_rules: %v", err)
	}
	gs.RankedEnv = env
	newRaw, err := creator.CompactValidSettings(gs)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"ok": true, "lines": nonNil(lines), "changed": !bytes.Equal(raw, newRaw)}
	if bytes.Equal(raw, newRaw) {
		return out, nil
	}
	if err := s.st.SaveSettings(cfg.ID, newRaw); err != nil {
		return nil, err
	}
	out["settings_digest"] = hostproto.SettingsDigest(newRaw)
	if in.Publish {
		l, err := creator.Publish(s.st)
		if err != nil {
			out["publish_error"] = s.redact(err.Error())
		} else {
			out["seq"] = l.Seq
		}
	}
	// A server its owner stopped stays stopped: the new settings apply at its next start.
	if s.cfg.Live && cfg.Enabled {
		if err := s.cfg.Sup.RestartServer(ctx, cfg.ID); err != nil {
			out["restart_error"] = s.redact(err.Error())
		} else {
			out["restarted"] = true
		}
	}
	return out, nil
}

// rankingPreview is POST /api/ranking/preview {server, game, ranking}: the server's own
// ikemen_ranking_preview RPC, called with its http_key on 127.0.0.1 only.
func (s *Server) rankingPreview(r *http.Request) (any, error) {
	var in struct {
		Server  string          `json:"server"`
		Game    string          `json:"game"`
		Ranking json.RawMessage `json:"ranking"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !s.cfg.Live {
		return nil, errNotLive
	}
	cfg, err := s.serverConfig(in.Server)
	if err != nil {
		return nil, err
	}
	if cfg.Role == store.RoleCreatorExternal {
		return nil, badRequest("a list-only server is not run here")
	}
	if !hostproto.ValidGameID(in.Game) {
		return nil, badRequest("game id")
	}
	x, err := s.st.Secrets(cfg.ID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{"game": in.Game, "ranking": in.Ranking})
	if err != nil {
		return nil, err
	}
	// With "unwrap" Nakama passes the body to the RPC as it is and answers with its result.
	body := payload
	u := "http://127.0.0.1:" + strconv.Itoa(cfg.Ports.NakamaAPI) + "/v2/rpc/ikemen_ranking_preview?unwrap=&http_key=" + url.QueryEscape(x.HTTPKey)
	ctx, cancel := ctxFor(r, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := loopbackClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, errors.New("the server's Nakama did not answer")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errf(http.StatusBadGateway, "preview_failed", "Nakama answered %d: %s", resp.StatusCode, s.redact(strings.TrimSpace(string(b))))
	}
	if !json.Valid(b) {
		return nil, errf(http.StatusBadGateway, "preview_failed", "Nakama's answer is not JSON")
	}
	return json.RawMessage(b), nil
}

// rankedReset is POST /api/ranked-reset {server, game, confirm}: confirm must be
// "RESET <game>".
func (s *Server) rankedReset(r *http.Request) (any, error) {
	var in struct {
		Server  string `json:"server"`
		Game    string `json:"game"`
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !hostproto.ValidGameID(in.Game) {
		return nil, badRequest("game id")
	}
	if in.Confirm != "RESET "+in.Game {
		return nil, badRequest("type RESET %s to confirm", in.Game)
	}
	if _, err := s.serverConfig(in.Server); err != nil {
		return nil, err
	}
	if !s.cfg.Live {
		return nil, errNotLive
	}
	ctx, cancel := ctxFor(r, 10*time.Minute)
	defer cancel()
	if err := s.cfg.Sup.ResetRanked(ctx, in.Server, in.Game); err != nil {
		return nil, err
	}
	return nil, nil
}

// ---- ports, UPnP, autostart, settings ----

// getPorts is GET /api/ports?server=&check=1: the Ports page (forwards, firewall, UPnP state)
// and, with check, the reachability checks of a running server.
func (s *Server) getPorts(r *http.Request) (any, error) {
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	id := r.URL.Query().Get("server")
	ext := 443
	var cfg store.ServerConfig
	if id != "" {
		if cfg, err = s.serverConfig(id); err != nil {
			return nil, err
		}
		if cfg.PublicPort != 0 {
			ext = cfg.PublicPort
		}
	}
	var res StepResult
	data := s.networkGuide(r.Context(), host, ext, &res)
	data["caddy_port"], data["external_port"], data["upnp"] = host.Caddy.HTTPSPort, ext, host.UPnP
	data["upnp_status"] = s.upnp.status()
	if r.URL.Query().Get("check") != "" && id != "" {
		if cfg.Role == store.RoleCreatorExternal {
			return nil, badRequest("a list-only server is not run here")
		}
		if !s.cfg.Live {
			return nil, errNotLive
		}
		s.checklist(r.Context(), id, &res)
		if ips, err := lookupHost(r.Context(), cfg.PublicHost); err == nil && len(ips) > 0 {
			rep, _ := s.cfg.OS.QuickWAN(r.Context(), netcheck.WANOptions{})
			st := netcheck.ClassifyWAN(netIP(rep.RouterWAN), ips[0])
			data["wan"] = map[string]any{"state": st, "advice": st.Advice(), "router_wan": rep.RouterWAN, "dns": ips[0].String()}
		}
	}
	res.Data = data
	return res.finish(), nil
}

func (s *Server) postUPnP(r *http.Request) (any, error) {
	var in struct {
		Enable bool `json:"enable"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	host.UPnP = in.Enable
	if err := s.st.SaveHost(host); err != nil {
		return nil, err
	}
	s.upnp.poke()
	return map[string]any{"ok": true, "upnp": in.Enable,
		"note": "Most routers refuse to open port 443 automatically; you will probably need the manual steps."}, nil
}

func (s *Server) postAutostart(r *http.Request) (any, error) {
	var in struct {
		Enable bool `json:"enable"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	var res StepResult
	s.setAutostart(in.Enable, &res)
	return res.finish(), nil
}

// postHostSettings is POST /api/settings/host (and POST /api/settings): the dashboard's Settings card (wake lock, the
// weekly update check, the UI port for the next start) and a regional server's auto-apply.
func (s *Server) postHostSettings(r *http.Request) (any, error) {
	var in struct {
		WakeLock    *bool  `json:"wake_lock"`
		UpdateCheck *bool  `json:"update_check"`
		UIPort      int    `json:"ui_port"`
		Server      string `json:"server"`
		AutoApply   *bool  `json:"auto_apply_settings"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	host, err := s.st.LoadHost()
	if err != nil {
		return nil, err
	}
	if in.WakeLock != nil {
		host.WakeLock = *in.WakeLock
	}
	if in.UpdateCheck != nil {
		host.UpdateCheck = *in.UpdateCheck
	}
	if in.UIPort != 0 && in.UIPort != host.UIPort {
		if err := s.checkUIPort(in.UIPort); err != nil {
			return nil, err
		}
		host.UIPort = in.UIPort
	}
	if err := s.st.SaveHost(host); err != nil {
		return nil, err
	}
	if in.WakeLock != nil && s.cfg.Sup != nil {
		s.cfg.Sup.SetWakeLock(*in.WakeLock)
	}
	if in.Server != "" && in.AutoApply != nil {
		cfg, err := s.serverConfig(in.Server)
		if err != nil {
			return nil, err
		}
		cfg.AutoApplySettings = *in.AutoApply
		if err := s.st.SaveServer(cfg); err != nil {
			return nil, err
		}
	}
	return map[string]any{"ok": true, "host": host}, nil
}

// applyPending is POST /api/settings/apply-pending {server, digest, accept_custom_modules}:
// the volunteer's OK for an update from the creator that changes modules, the Nakama version
// or the game (spec §2.4.3). digest is the one GET /api/settings/pending showed: a different
// update waiting is refused, so only what the volunteer reviewed is applied.
func (s *Server) applyPending(r *http.Request) (any, error) {
	var in struct {
		Server              string `json:"server"`
		Digest              string `json:"digest"`
		AcceptCustomModules bool   `json:"accept_custom_modules"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if _, err := s.serverConfig(in.Server); err != nil {
		return nil, err
	}
	if in.Digest == "" {
		return nil, badRequest("look at the update first: the digest of the update you reviewed is missing")
	}
	ctx, cancel := ctxFor(r, 10*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	err := regional.ApplyPending(ctx, s.st, in.Server, in.Digest, in.AcceptCustomModules, s.restarter())
	switch {
	case errors.Is(err, regional.ErrPendingChanged):
		return nil, errf(http.StatusConflict, "pending_changed", "The creator's update changed since you looked at it. Look at it again before you apply it.")
	case errors.Is(err, regional.ErrCustomModules):
		return nil, errf(http.StatusBadRequest, "custom_modules", "This update brings custom server code. Review it and tick that you accept it first.")
	case err != nil:
		return nil, err
	}
	cfg, err := s.serverConfig(in.Server)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "restarted": s.cfg.Live && cfg.Enabled}, nil
}

// pendingReview is GET /api/settings/pending?server=: what an update waiting for the
// volunteer's OK changes, with the official label or the custom-modules review.
func (s *Server) pendingReview(r *http.Request) (any, error) {
	id := r.URL.Query().Get("server")
	if _, err := s.serverConfig(id); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 2*time.Minute)
	defer cancel()
	p, err := regional.ReviewPending(ctx, s.st, id)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{"pending": false}, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"pending": true, "review": p}, nil
}

// ---- folder picker ----

// fsList is GET /api/fs/list?path=: the folders in a folder (never files, never contents), for
// the folder picker. An empty path starts at the home folder.
// localDrivePath reports whether the folder picker may read p on goos. On Windows only a
// drive letter path (C:\...) is local: a UNC path (\\server\share), a device path (\\?\,
// \\.\) or a \??\ path would make Windows connect to another computer with the user's
// credentials (an NTLM login to whoever the path names) or open a device.
func localDrivePath(p, goos string) bool {
	if goos != "windows" {
		return true
	}
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return false
	}
	c := p[0] | 0x20
	return c >= 'a' && c <= 'z'
}

func (s *Server) fsList(r *http.Request) (any, error) {
	p := r.URL.Query().Get("path")
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		p = home
	}
	if !filepath.IsAbs(p) {
		return nil, badRequest("the path must be absolute")
	}
	if !localDrivePath(p, runtime.GOOS) {
		return nil, badRequest("choose a folder on a drive of this computer (C:\\...), not a network or device path")
	}
	p = filepath.Clean(p)
	ents, err := os.ReadDir(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errf(http.StatusNotFound, "not_found", "no such folder")
		}
		return nil, badRequest("cannot read that folder")
	}
	dirs := []string{}
	for _, e := range ents {
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(p, e.Name())); err == nil {
				isDir = fi.IsDir()
			}
		}
		if isDir {
			dirs = append(dirs, e.Name())
		}
		if len(dirs) >= 5000 {
			break
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i]) < strings.ToLower(dirs[j]) })
	out := map[string]any{"path": p, "dirs": dirs, "separator": string(filepath.Separator)}
	if parent := filepath.Dir(p); parent != p {
		out["parent"] = parent
	}
	if runtime.GOOS == "windows" {
		var roots []string
		for c := 'A'; c <= 'Z'; c++ {
			d := string(c) + `:\`
			if _, err := os.Stat(d); err == nil {
				roots = append(roots, d)
			}
		}
		out["roots"] = roots
	}
	return out, nil
}
