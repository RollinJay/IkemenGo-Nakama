package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/gamefolder"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/nakamarun"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// DefaultStunServers are the STUN servers a new game's settings name (the creator can change
// them in the answers).
var DefaultStunServers = []string{"stun.l.google.com:19302", "stun.cloudflare.com:3478"}

// Regions are the region choices of the identity step (spec §1.1 step 4), id -> default label,
// built from the shared region table (hostproto.Regions); others are custom.
var Regions = regionLabels()

func regionLabels() map[string]string {
	m := make(map[string]string, len(hostproto.Regions))
	for _, r := range hostproto.Regions {
		m[r.ID] = r.Label
	}
	return m
}

// insideDir reports whether path lies inside (or is) dir.
func insideDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// stepGame is "Your game folder" (spec §1.1 step 3): inspect an existing folder, start a new
// one from the fork's signed release zips, or update a folder's engine files (plan first).
func (s *Server) stepGame(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := &ws.Answers
	if a.GameDir == "" || !filepath.IsAbs(a.GameDir) {
		r.add("game_dir", "Game folder", levelFail, "choose the game folder (a full path)")
		return r.finish(), nil
	}
	a.GameDir = filepath.Clean(a.GameDir)
	if insideDir(s.st.Root, a.GameDir) {
		r.add("game_dir", "Game folder", levelFail, "the ikemen-host data folder is inside this game folder; its keys would end up in zips. Use another data folder.")
		return r.finish(), nil
	}
	mode := gamefolder.InstallNew
	if a.Engine == nil || a.Engine.Mode == "" || a.Engine.Mode == "existing" {
		mode = ""
	} else {
		mode = a.Engine.Mode
	}
	data := map[string]any{}
	if ws.check && (mode == gamefolder.InstallNew || mode == gamefolder.InstallUpdate) {
		// A check changes nothing: the engine files are written when the step is saved.
		r.add("engine", "Engine files", levelOK, "the fork's files are downloaded and put in place when you press Next")
		if mode == gamefolder.InstallNew {
			r.Data = data
			return r.finish(), nil
		}
		mode = ""
	}
	if mode != "" && mode != gamefolder.InstallPlanUpdate {
		if err := s.gameWritesAllowed(); err != nil {
			r.addErr("background", "Game folder", err)
			return r.finish(), nil
		}
	}
	switch mode {
	case "":
	case gamefolder.InstallNew, gamefolder.InstallUpdate, gamefolder.InstallPlanUpdate:
		e := a.Engine
		if e.Tag == "nightly" && !e.NightlyOK {
			r.add("release", "Fork release", levelFail, "the nightly build changes all the time; tick that you understand before using it")
			return r.finish(), nil
		}
		repo := e.Repo
		if repo == "" {
			repo = forkrel.DefaultRepo
		}
		rel, err := gamefolder.FetchForkRelease(ctx, s.cfg.ForkClient, repo, e.Tag)
		if err != nil {
			r.addErr("release", "Fork release (signed)", err)
			return r.finish(), nil
		}
		r.add("release", "Fork release (signed)", levelOK, rel.Repo+" "+rel.Tag)
		platforms := e.Platforms
		if len(platforms) == 0 {
			platforms = []string{"windows", "linux", "macos"}
		}
		files, err := gamefolder.InstallEngine(ctx, s.cfg.ForkClient, rel, platforms, a.GameDir, mode, s.st.Path("backups"))
		if err != nil {
			r.addErr("engine", "Engine files", err)
			return r.finish(), nil
		}
		verb := map[string]string{gamefolder.InstallNew: "unpacked", gamefolder.InstallUpdate: "replaced (backup in the data folder's backups)",
			gamefolder.InstallPlanUpdate: "would be replaced"}[mode]
		r.add("engine", "Engine files", levelOK, fmt.Sprintf("%d files %s", len(files), verb))
		data["files"], data["release"] = files, rel.Tag
		if mode == gamefolder.InstallPlanUpdate {
			r.Data = data
			return r.finish(), nil
		}
	default:
		r.add("engine", "Engine files", levelFail, "choose an existing game folder, a new one, or an update of the engine files")
		return r.finish(), nil
	}
	rep, err := gamefolder.Inspect(a.GameDir)
	if err != nil {
		r.addErr("inspect", "Game folder", err)
		return r.finish(), nil
	}
	data["report"] = rep
	if len(rep.EngineBinaries) == 0 {
		r.add("engine_found", "Engine programs", levelWarn, "no engine program found at the top of the folder")
	} else {
		r.add("engine_found", "Engine programs", levelOK, strings.Join(rep.EngineBinaries, ", "))
	}
	if rep.ForkEngine {
		r.add("fork", "IKEMEN GO fork scripts", levelOK, "")
	} else {
		r.add("fork", "IKEMEN GO fork scripts", levelWarn, "external/script/online.lua is not the fork's; online play needs the fork's engine files (Update the engine files)")
	}
	for _, p := range rep.Problems {
		r.add("problem", "Game folder", levelWarn, p)
	}
	data["suggest"] = suggestIdentity(a.GameDir, rep)
	r.Data = data
	return r.finish(), nil
}

var nonGameID = regexp.MustCompile(`[^a-z0-9_]+`)

// suggestIdentity proposes the game id from the folder name and the build and title from an
// existing servers.json.
func suggestIdentity(dir string, rep gamefolder.Report) map[string]string {
	game := nonGameID.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "_")
	game = strings.Trim(game, "_")
	if len(game) > 32 {
		game = game[:32]
	}
	out := map[string]string{"game": game}
	if f := rep.ServersJSON; f != nil {
		for _, p := range f.Servers {
			if p.ID == f.Default || out["build"] == "" {
				if p.Build != "" {
					out["build"] = p.Build
				}
				if p.Game != "" {
					out["game"] = p.Game
				}
				if p.Name != "" {
					out["title"] = p.Name
				}
			}
		}
	}
	return out
}

// stepIdentity is "Game identity" (spec §1.1 step 4).
func (s *Server) stepIdentity(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := &ws.Answers
	if !hostproto.ValidGameID(a.Game) {
		r.add("game", "Game id", levelFail, "lower-case letters, digits and _ (1-32)")
	} else {
		r.add("game", "Game id", levelOK, "Changing it later starts every rating over.")
	}
	if !hostproto.ValidBuild(a.Build) {
		r.add("build", "Build", levelFail, "letters, digits, '.', '_' and '-' (1-64)")
	} else {
		r.add("build", "Build", levelOK, "Change it whenever content, [Common] config, scripts or the engine change: players on different builds never match.")
	}
	if !printable(a.Title, 1, 48) {
		r.add("title", "Title", levelFail, "1-48 plain characters")
	}
	if !printable(a.CreatorName, 1, 32) {
		r.add("creator_name", "Your public name", levelFail, "1-32 plain characters")
	}
	if !hostproto.ValidRegionID(a.Region) {
		r.add("region", "Your server's region", levelFail, "a region id: lower-case letters, digits and '-' (1-16)")
	} else {
		if a.RegionLabel == "" {
			a.RegionLabel = Regions[a.Region]
		}
		if !printable(a.RegionLabel, 1, 32) {
			r.add("region_label", "Region name", levelFail, "1-32 plain characters")
		}
	}
	if a.ServerID == "" && hostproto.ValidGameID(a.Game) && hostproto.ValidRegionID(a.Region) {
		a.ServerID = strings.ReplaceAll(a.Game, "_", "-") + "-" + a.Region
	}
	if !hostproto.ValidServerID(a.ServerID) {
		r.add("server_id", "Server id", levelFail, "lower-case letters, digits and '-' (1-32), starting with a letter or digit")
	} else if ws.ServerID == "" {
		if _, err := s.st.LoadServer(a.ServerID); err == nil {
			r.add("server_id", "Server id", levelFail, "a server "+a.ServerID+" already exists in this data folder")
		}
	}
	r.Data = map[string]any{"server_id": a.ServerID, "region_label": a.RegionLabel, "regions": Regions}
	return r.finish(), nil
}

// writeEmbeddedModules writes the fork modules built into ikemen-host into a new folder under
// run/, for checks before a server exists. The caller removes it.
func (s *Server) writeEmbeddedModules() (string, error) {
	dir, err := os.MkdirTemp(s.st.Path("run"), "modules-")
	if err != nil {
		return "", err
	}
	err = fs.WalkDir(ikemenmodules.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".lua") || strings.Contains(p, "/") {
			return err
		}
		b, err := fs.ReadFile(ikemenmodules.FS, p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, p), b, 0o600)
	})
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// compactObject checks that raw is a JSON object (or empty/null) and compacts it.
func compactObject(raw json.RawMessage) (json.RawMessage, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return nil, nil
	}
	if t[0] != '{' {
		return nil, errors.New("must be a JSON object")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, t); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

var digitsRE = regexp.MustCompile(`^[0-9]{1,10}$`)

// rankingEnv is the runtime env the ranking check sees: IKEMEN_RANKING, IKEMEN_RANKED_RULES
// and the ranked_env values, as Nakama gets them.
func rankingEnv(ranking, rules json.RawMessage, env map[string]string) (map[string]string, error) {
	out := map[string]string{}
	rk, err := compactObject(ranking)
	if err != nil {
		return nil, fmt.Errorf("ranking: %w", err)
	}
	rr, err := compactObject(rules)
	if err != nil {
		return nil, fmt.Errorf("ranked_rules: %w", err)
	}
	if rk != nil {
		out["IKEMEN_RANKING"] = string(rk)
	}
	if rr != nil {
		out["IKEMEN_RANKED_RULES"] = string(rr)
	}
	for k, v := range env {
		allowed := false
		for _, a := range hostproto.RankedEnvKeys {
			allowed = allowed || a == k
		}
		if !allowed {
			return nil, fmt.Errorf("ranked_env: %s is not one of %s", k, strings.Join(hostproto.RankedEnvKeys, ", "))
		}
		if !digitsRE.MatchString(v) {
			return nil, fmt.Errorf("ranked_env: %s must be 1-10 digits", k)
		}
		out[k] = v
	}
	return out, nil
}

// checkRanking runs rankcheck on modulesDir ("" = the embedded fork modules).
func (s *Server) checkRanking(modulesDir string, ranking, rules json.RawMessage, env map[string]string) (problems, lines []string, err error) {
	e, err := rankingEnv(ranking, rules, env)
	if err != nil {
		return nil, nil, err
	}
	if modulesDir == "" {
		dir, err := s.writeEmbeddedModules()
		if err != nil {
			return nil, nil, err
		}
		defer os.RemoveAll(dir)
		modulesDir = dir
	}
	return rankcheck.Check(modulesDir, e)
}

// stepRanking is "Ranking" (spec §1.1 step 5): the ranking and ranked rules checked the way
// the server will check them when it starts.
func (s *Server) stepRanking(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	problems, lines, err := s.checkRanking("", a.Ranking, a.RankedRules, a.RankedEnv)
	if err != nil {
		r.addErr("ranking", "Ranking settings", err)
		return r.finish(), nil
	}
	for _, p := range problems {
		r.add("ranking", "Ranking settings", levelFail, p)
	}
	if len(problems) == 0 {
		r.add("ranking", "Ranking settings", levelOK, "the server modules accept them")
	}
	r.Data = map[string]any{"lines": lines, "problems": problems}
	return r.finish(), nil
}

// stepStart is "Start the server" (spec §1.1 step 8, §1.3 step 6).
func (s *Server) stepStart(ctx context.Context, ws *WizardState, sec Secrets) (StepResult, error) {
	if ws.Flow == FlowJoin {
		return s.stepJoinStart(ctx, ws, sec)
	}
	var r StepResult
	if ws.check {
		s.checkStarted(ctx, ws.ServerID, &r)
		return r.finish(), nil
	}
	cfg, err := s.makeCreatorServer(ws)
	if err != nil {
		r.addErr("server", "Server set up", err)
		return r.finish(), nil
	}
	ws.ServerID = cfg.ID
	r.add("server", "Server set up", levelOK, cfg.ID+" at "+publicURL(cfg.PublicHost, cfg.PublicPort))
	s.EnsureJobs()
	s.startAndCheck(ctx, cfg.ID, &r)
	return r.finish(), nil
}

func randomServerKey() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// makeCreatorServer writes the creator's server from the answers: its config (role creator,
// fresh ports and server key the first time), its modules bundle and its settings, and makes
// it the list's default server. Running it again updates the same server.
func (s *Server) makeCreatorServer(ws *WizardState) (store.ServerConfig, error) {
	a := ws.Answers
	for _, need := range []struct {
		ok   bool
		what string
	}{
		{hostproto.ValidServerID(a.ServerID) && hostproto.ValidGameID(a.Game), "the game identity step"},
		{a.Public.Host != "", "the public name step"},
	} {
		if !need.ok {
			return store.ServerConfig{}, fmt.Errorf("finish %s first", need.what)
		}
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return store.ServerConfig{}, err
	}
	cfg, err := s.st.LoadServer(a.ServerID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cfg, err
	}
	if errors.Is(err, fs.ErrNotExist) {
		cfg = store.ServerConfig{ID: a.ServerID, Role: store.RoleCreator, Enabled: true, ServerKey: randomServerKey(),
			ModulesSource: "embedded", AutoApplySettings: true}
		api, pg := a.Ports.NakamaAPI, a.Ports.Postgres
		if api == 0 || pg == 0 {
			fa, fp, err := s.st.FreeServerPorts()
			if err != nil {
				return cfg, err
			}
			if api == 0 {
				api = fa
			}
			if pg == 0 {
				pg = fp
			}
		}
		cfg.Ports.NakamaAPI, cfg.Ports.NakamaConsole, cfg.Ports.Postgres = api, api+1, pg
	} else if cfg.Role != store.RoleCreator {
		return cfg, fmt.Errorf("server %s already exists as a %s server", cfg.ID, cfg.Role)
	}
	cfg.Title, cfg.Region, cfg.RegionLabel = a.Title, a.Region, a.RegionLabel
	cfg.Operator = a.CreatorName
	cfg.PublicHost, cfg.PublicPort = a.Public.Host, a.Public.Port
	cfg.GameDir = a.GameDir
	if err := s.st.SaveServer(cfg); err != nil {
		return cfg, err
	}
	if _, err := s.st.Secrets(cfg.ID); err != nil {
		return cfg, err
	}
	dir, _, err := supervisor.DeployModules(s.st, cfg)
	if err != nil {
		return cfg, fmt.Errorf("modules: %w", err)
	}
	ref, err := publicinfo.PublishModules(s.st, cfg.ID, dir)
	if err != nil {
		return cfg, err
	}
	nakamaVersion := host.Programs["nakama"].Version
	if nakamaVersion == "" {
		nakamaVersion = programs.Embedded().Default(programs.Nakama)
	}
	stun := a.StunServers
	if len(stun) == 0 {
		stun = DefaultStunServers
	}
	ranking, err := compactObject(a.Ranking)
	if err != nil {
		return cfg, fmt.Errorf("ranking: %w", err)
	}
	rules, err := compactObject(a.RankedRules)
	if err != nil {
		return cfg, fmt.Errorf("ranked_rules: %w", err)
	}
	gs := hostproto.GameSettings{V: 1, Game: a.Game, Build: a.Build, Title: a.Title, CreatorName: a.CreatorName,
		NakamaVersion: nakamaVersion, Modules: ref, Ranking: ranking, RankedRules: rules, RankedEnv: a.RankedEnv,
		StunServers: stun, RelayRecommended: boolOr(a.RelayRecommended, host.Relay.Enabled)}
	raw, err := creator.CompactValidSettings(gs)
	if err != nil {
		return cfg, err
	}
	if old, _, err := s.st.Settings(cfg.ID); err != nil || !bytes.Equal(old, raw) {
		if err := s.st.SaveSettings(cfg.ID, raw); err != nil {
			return cfg, err
		}
	}
	ls, err := creator.LoadListState(s.st)
	if err != nil {
		return cfg, err
	}
	if ls.DefaultServer == "" || ls.DefaultServer == cfg.ID {
		if err := creator.SetDefaultServer(s.st, cfg.ID, nil); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// localCAPool is Caddy's local CA in test mode (tls internal), for the local TLS check.
func (s *Server) localCAPool() *x509.CertPool {
	if !store.TestMode() {
		return nil
	}
	b, err := os.ReadFile(caddy.LocalCARoot(s.st.Path("caddy", "data")))
	if err != nil {
		return nil
	}
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(b) {
		return nil
	}
	return p
}

// checkStarted is the start step's check: the live checklist of a server that exists and runs,
// without starting or changing anything.
func (s *Server) checkStarted(ctx context.Context, id string, r *StepResult) {
	if id == "" {
		r.add("server", "Server set up", levelFail, "press Start the server")
		return
	}
	if _, err := s.st.LoadServer(id); err != nil {
		r.addErr("server", "Server set up", err)
		return
	}
	if !s.cfg.Live || s.cfg.Sup == nil {
		r.add("start", "Server started", levelOK, "saved; it starts when the supervisor runs (ikemen-host run)")
		return
	}
	s.checklist(ctx, id, r)
}

// startAndCheck starts a server (when the supervisor runs) and runs the live checklist of
// spec §1.1 step 8.
func (s *Server) startAndCheck(ctx context.Context, id string, r *StepResult) {
	if !s.cfg.Live || s.cfg.Sup == nil {
		r.add("start", "Server started", levelOK, "saved; it starts when the supervisor runs (ikemen-host run)")
		return
	}
	if err := SyncBundle(s.st, id); err != nil {
		r.addErr("modules", "Server modules", err)
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// Going through the wizard again (a new build, ranking rules, public name...) saves new
	// settings while the server may still run with the old ones: it is then restarted, and
	// Caddy is regenerated for a new public name or port.
	restarted, err := false, error(nil)
	if u, ok := s.cfg.Sup.(serverUpdater); ok {
		restarted, err = u.StartUpdated(sctx, id)
	} else {
		err = s.cfg.Sup.StartServer(sctx, id)
	}
	if err != nil {
		r.addErr("start", "Server started", err)
		return
	}
	if restarted {
		r.add("restart", "Server restarted with the new settings", levelOK, "")
	}
	if err := s.cfg.Sup.ReloadCaddy(); err != nil {
		r.add("caddy_reload", "Caddy uses the new settings", levelWarn, s.redact(err.Error()))
	}
	if cfg, err := s.st.LoadServer(id); err == nil && !cfg.Enabled {
		cfg.Enabled = true
		s.st.SaveServer(cfg)
	}
	s.checklist(ctx, id, r)
}

// checklist reports a running server's chain (spec §1.1 step 8 items 1-8).
func (s *Server) checklist(ctx context.Context, id string, r *StepResult) {
	cfg, err := s.st.LoadServer(id)
	if err != nil {
		r.addErr("server", "Server", err)
		return
	}
	host, _ := s.st.LoadHost()
	var status supervisor.ServerStatus
	for _, x := range s.cfg.Sup.Status() {
		if x.ID == id {
			status = x
		}
	}
	pgState := status.Components[supervisor.Postgres]
	r.add("postgres", "PostgreSQL running on 127.0.0.1", levelOf(pgState == supervisor.Running), fmt.Sprintf("port %d (%s)", cfg.Ports.Postgres, pgState))
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = nakamarun.Healthcheck(hctx, cfg.Ports.NakamaAPI)
	cancel()
	if err != nil {
		r.addErr("nakama", "Nakama answers /healthcheck", err)
	} else {
		r.add("nakama", "Nakama answers /healthcheck", levelOK, fmt.Sprintf("port %d", cfg.Ports.NakamaAPI))
	}
	tres, err := netcheck.LocalTLS(ctx, cfg.PublicHost, host.Caddy.HTTPSPort, netcheck.TLSOptions{RootCAs: s.localCAPool()})
	if err != nil || tres.Status != http.StatusOK {
		detail := fmt.Sprintf("status %d", tres.Status)
		if err != nil {
			detail = err.Error()
		}
		r.add("caddy", "Caddy passes requests to Nakama", levelFail, detail)
	} else {
		r.add("caddy", "Caddy passes requests to Nakama", levelOK, fmt.Sprintf("https on port %d for %s", host.Caddy.HTTPSPort, cfg.PublicHost))
	}
	cert, ok, err := caddy.CertObtained(s.st.Path("caddy", "data"), cfg.PublicHost)
	switch {
	case err != nil:
		r.add("certificate", "The internet reached this computer", levelWarn, err.Error())
	case ok && cert.ACME:
		r.add("certificate", "The internet reached this computer", levelOK, "certificate from "+cert.IssuerCN+" until "+cert.NotAfter.Format("2006-01-02"))
	case ok && store.TestMode():
		r.add("certificate", "The internet reached this computer", levelOK, "test mode: Caddy's local certificate")
	default:
		r.add("certificate", "The internet reached this computer", levelWarn,
			"no certificate yet. Check that the router forwards TCP 443 to this computer's port and that the firewall allows Caddy; the Ports page lists the steps.")
	}
	if host.Relay.Enabled {
		comps, errs := s.cfg.Sup.MachineStatus()
		st := comps[supervisor.Relay]
		detail := fmt.Sprintf("UDP port %d", host.Relay.Port)
		if e := errs[supervisor.Relay]; e != "" {
			detail += ": " + e
		}
		r.add("relay", "UDP relay listening", levelWarnIf(st != supervisor.Running), detail)
	}
	if ok && cert.ACME {
		s.hairpinCheck(ctx, cfg, r)
	}
}

func levelOf(ok bool) int {
	if ok {
		return levelOK
	}
	return levelFail
}

func levelWarnIf(warn bool) int {
	if warn {
		return levelWarn
	}
	return levelOK
}

// hairpinCheck tells whether this network reaches the server's public address (spec §5.4
// step 2); when not, the creator's own game should use the local profile.
func (s *Server) hairpinCheck(ctx context.Context, cfg store.ServerConfig, r *StepResult) {
	ips, err := lookupHost(ctx, cfg.PublicHost)
	if err != nil || len(ips) == 0 {
		return
	}
	ext := cfg.PublicPort
	if ext == 0 {
		ext = 443
	}
	if _, err := netcheck.Hairpin(ctx, ips[0], cfg.PublicHost, ext, netcheck.TLSOptions{Verify: true}); err != nil {
		r.add("hairpin", "Players on your own network can reach it", levelWarn,
			"Your router doesn't let this network reach your public address. Players outside are fine; for your own copy of the game write the local profile.")
		return
	}
	r.add("hairpin", "Players on your own network can reach it", levelOK, "")
}

// stepKeys is "Add multiplayer to your game", parts a-d (spec §1.1 step 10): the root key
// (its file comes back for download), the recovery key (its file comes back, then only its
// public key stays), the publishing key with its delegation, and the first signed list.
func (s *Server) stepKeys(ctx context.Context, ws *WizardState, sec Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	ck, err := s.st.LoadCreatorKeys()
	if err != nil {
		return r, err
	}
	if len(ck.Roots) > 0 {
		r.add("keys", "Creator keys", levelOK, "the keys exist; fingerprint "+ck.Fingerprint)
		if ws.check {
			r.Data = map[string]any{"fingerprint": ck.Fingerprint}
			return r.finish(), nil
		}
		if ls, err := creator.LoadListState(s.st); err == nil && ls.Seq == 0 {
			s.publishInto(&r)
		}
		if a.RecoveryKey.Saved && !ck.RecoverySaved {
			ck.RecoverySaved = true
			s.st.SaveCreatorKeys(ck)
		}
		r.Data = map[string]any{"fingerprint": ck.Fingerprint}
		return r.finish(), nil
	}
	if _, err := s.creatorServer(); err != nil {
		r.add("server", "Your server", levelFail, "set up the server first")
		return r.finish(), nil
	}
	if len(sec.RootPassphrase) < store.MinPassphrase {
		r.add("root", "Root key passphrase", levelFail, fmt.Sprintf("at least %d characters", store.MinPassphrase))
		return r.finish(), nil
	}
	recPass := sec.RecoveryPassphrase
	if a.RecoveryKey.Skip {
		if !a.RecoveryKey.SkipUnderstood {
			r.add("recovery", "Recovery key", levelFail, "tick: I understand that without it, a stolen or lost root key means shipping a new game zip")
			return r.finish(), nil
		}
		recPass = ""
		r.add("recovery", "Recovery key", levelWarn, "skipped: a stolen or lost root key means shipping a new game zip")
	} else if len(recPass) < store.MinPassphrase {
		r.add("recovery", "Recovery key passphrase", levelFail, fmt.Sprintf("at least %d characters", store.MinPassphrase))
		return r.finish(), nil
	} else if recPass == sec.RootPassphrase {
		r.add("recovery", "Recovery key passphrase", levelWarn, "the same passphrase as the root key: one leak opens both")
	}
	if ws.check {
		r.add("keys", "Creator keys", levelOK, "the keys are made when you press Make my keys")
		return r.finish(), nil
	}
	keep := boolOr(a.RootKey.KeepOnDisk, true)
	rootFile, recFile, err := creator.SetupKeys(s.st, sec.RootPassphrase, recPass, keep)
	if err != nil {
		r.addErr("keys", "Creator keys", err)
		return r.finish(), nil
	}
	ck, err = s.st.LoadCreatorKeys()
	if err != nil {
		return r, err
	}
	if a.RecoveryKey.Saved && recFile != nil {
		ck.RecoverySaved = true
		if err := s.st.SaveCreatorKeys(ck); err != nil {
			return r, err
		}
	}
	r.add("root", "Root key", levelOK, "fingerprint "+ck.Fingerprint+". Download root.ikkey and keep it safe: it is the backup, and the same passphrase opens it.")
	if recFile != nil {
		r.add("recovery", "Recovery key", levelOK, "Download the recovery file and keep it somewhere other than this computer.")
	}
	r.add("publishing", "Publishing key", levelOK, "made; your root key vouches for it for 120 days. Renew it on the Keys page (or with ikemen-host key delegate) in the last 30 days.")
	s.publishInto(&r)
	game := ws.Answers.Game
	if game == "" {
		game = "game"
	}
	r.Data = map[string]any{"fingerprint": ck.Fingerprint, "root_file": rootFile, "root_file_name": "root.ikkey",
		"recovery_file": recFile, "recovery_file_name": game + "-recovery.ikkey", "kept_on_disk": keep}
	s.EnsureJobs()
	return r.finish(), nil
}

func (s *Server) publishInto(r *StepResult) {
	l, err := creator.Publish(s.st)
	if err != nil {
		r.addErr("publish", "Signed server list published", err)
		return
	}
	r.add("publish", "Signed server list published", levelOK, fmt.Sprintf("%d server(s) in the list", len(l.Servers)))
}

// stepProfile is spec §1.1 step 10 e-f: the game's servers.json (the creator's profile and the
// signed directory), the screenpack's online menu items and, for hairpin NAT, the local profile.
func (s *Server) stepProfile(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	if err := s.gameWritesAllowed(); err != nil {
		r.addErr("background", "Game folder", err)
		return r.finish(), nil
	}
	a := ws.Answers
	if a.GameDir == "" {
		r.add("game_dir", "Game folder", levelFail, "choose the game folder first")
		return r.finish(), nil
	}
	if ws.check {
		f := false
		a.WriteGameProfile, a.AddMenuItems, a.LocalProfile = &f, &f, &f
	}
	id := ws.ServerID
	if id == "" {
		var err error
		if id, err = s.creatorServer(); err != nil {
			if ws.check { // a check shows a failed line, not an error, before the server exists
				r.add("server", "Your server", levelFail, "set up the server first")
				return r.finish(), nil
			}
			return r, err
		}
	}
	data, err := s.writeGameFiles(a.GameDir, id, boolOr(a.WriteGameProfile, false), boolOr(a.AddMenuItems, false), boolOr(a.LocalProfile, false), &r)
	if err != nil {
		return r, err
	}
	r.Data = data
	return r.finish(), nil
}

// writeGameFiles writes what was asked into the game folder and reports the screenpack's
// online menu items.
func (s *Server) writeGameFiles(dir, id string, profile, menu, local bool, r *StepResult) (map[string]any, error) {
	data := map[string]any{}
	rep, err := gamefolder.Inspect(dir)
	if err != nil {
		r.addErr("inspect", "Game folder", err)
		return data, nil
	}
	var missing []string
	for _, it := range gamefolder.OnlineItems {
		if !rep.MenuItems[it] {
			missing = append(missing, it)
		}
	}
	data["motif"], data["missing_menu_items"] = rep.Motif, missing
	own, err := creator.OwnProfile(s.st, id)
	if profile || local {
		if err != nil {
			r.addErr("profile", "Game profile", err)
			return data, nil
		}
	}
	if profile {
		d, err := creator.Directory(s.st)
		if err != nil {
			r.addErr("profile", "Game profile (servers.json)", err)
			return data, nil
		}
		backup, err := gamefolder.WriteServersJSON(dir, []hostproto.ClientProfile{own}, d)
		if err != nil {
			r.addErr("profile", "Game profile (servers.json)", err)
			return data, nil
		}
		detail := gamefolder.ServersJSONPath + " written with the signed server list"
		if backup != "" {
			detail += "; the old file is kept as " + filepath.Base(backup)
		}
		r.add("profile", "Game profile (servers.json)", levelOK, detail)
	}
	switch {
	case len(missing) == 0:
		r.add("menu", "Online menu items", levelOK, "the screenpack names every online item")
	case menu:
		backup, err := gamefolder.AddOnlineMenuItems(dir, missing)
		if err != nil {
			r.addErr("menu", "Online menu items", err)
		} else {
			r.add("menu", "Online menu items", levelOK, "added "+strings.Join(missing, ", ")+" (backup "+filepath.Base(backup)+")")
		}
	default:
		r.add("menu", "Online menu items", levelWarn, "missing: "+strings.Join(missing, ", ")+" (Add the missing items)")
	}
	if local {
		cfg, err := s.st.LoadServer(id)
		if err == nil && cfg.Role == store.RoleCreatorExternal {
			err = errors.New("a list-only server's Nakama is not run here")
		}
		if err == nil {
			var p string
			if p, err = gamefolder.WriteLocalProfile(dir, own, cfg.Ports.NakamaAPI); err == nil {
				r.add("local_profile", "Local profile", levelOK, p+": start your own copy with -nakama-config "+gamefolder.LocalProfilePath)
			}
		}
		if err != nil {
			r.addErr("local_profile", "Local profile", err)
		}
	}
	return data, nil
}

// stepZip is "Make the zip" (spec §1.1 step 11).
func (s *Server) stepZip(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	if err := s.gameWritesAllowed(); err != nil {
		r.addErr("background", "Game folder", err)
		return r.finish(), nil
	}
	a := ws.Answers
	if a.GameDir == "" {
		r.add("game_dir", "Game folder", levelFail, "choose the game folder first")
		return r.finish(), nil
	}
	z := ZipAnswers{}
	if a.Zip != nil {
		z = *a.Zip
	}
	if ws.check {
		if _, err := os.Stat(a.GameDir); err != nil {
			r.addErr("game_dir", "Game folder", err)
		} else {
			r.add("zip", "Zips", levelOK, "the zips are made when you press Make the zip")
		}
		return r.finish(), nil
	}
	files, err := s.packageZip(a.GameDir, z)
	if err != nil {
		r.addErr("zip", "Zips", err)
		return r.finish(), nil
	}
	r.add("zip", "Zips", levelOK, strings.Join(files, ", "))
	r.Data = map[string]any{"files": files}
	return r.finish(), nil
}

func (s *Server) packageZip(dir string, z ZipAnswers) ([]string, error) {
	return gamefolder.PackageZip(dir, gamefolder.ZipOptions{Store: s.st, OutDir: z.OutDir, AndroidAPK: z.AndroidAPK,
		ProfileID: z.ProfileID, Exclude: z.Exclude, Platforms: z.Platforms})
}

// stepExisting is "Your existing server(s)" of the list-only creator (spec §1.1a step 3).
func (s *Server) stepExisting(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	if a.Existing == nil {
		r.add("existing", "Existing server", levelFail, "describe the existing server")
		return r.finish(), nil
	}
	e := *a.Existing
	fill := func(dst *string, v string) {
		if *dst == "" {
			*dst = v
		}
	}
	fill(&e.ServerID, a.ServerID)
	fill(&e.Title, a.Title)
	fill(&e.Region, a.Region)
	fill(&e.RegionLabel, a.RegionLabel)
	fill(&e.Game, a.Game)
	fill(&e.Build, a.Build)
	fill(&e.CreatorName, a.CreatorName)
	if e.NakamaVersion == "" && a.ProgramPaths["nakama"] != "" {
		v, err := programs.ProbeVersion(programs.Nakama, a.ProgramPaths["nakama"])
		if err != nil {
			r.addErr("nakama_version", "Nakama version", err)
			return r.finish(), nil
		}
		e.NakamaVersion = v
	}
	if len(e.StunServers) == 0 {
		e.StunServers = DefaultStunServers
	}
	if e.NakamaYAML != "" {
		imp, err := creator.ImportNakamaYAML(e.NakamaYAML)
		if err != nil {
			r.addErr("import", "Settings imported from the Nakama config", err)
			return r.finish(), nil
		}
		r.add("import", "Settings imported from the Nakama config", levelOK, "ranking, ranked rules and modules folder "+imp.ModulesDir)
	}
	if ws.check {
		if !hostproto.ValidServerID(e.ServerID) || !hostproto.ValidHost(e.PublicHost) {
			r.add("existing", "Existing server", levelFail, "type the server id and the host name players connect to")
		} else {
			r.add("existing", "Existing server", levelOK, e.ServerID+" at "+publicURL(e.PublicHost, e.PublicPort))
		}
		return r.finish(), nil
	}
	if err := creator.SetupExternal(s.st, e); err != nil {
		r.addErr("existing", "Existing server", err)
		return r.finish(), nil
	}
	ws.ServerID = e.ServerID
	cfg, err := s.st.LoadServer(e.ServerID)
	if err != nil {
		return r, err
	}
	snippet, err := creator.CaddySnippet(cfg.ExportDir)
	if err != nil {
		return r, err
	}
	r.add("existing", "Existing server", levelOK, e.ServerID+" at "+publicURL(cfg.PublicHost, cfg.PublicPort)+"; ikemen-host never runs it")
	s.EnsureJobs()
	r.Data = map[string]any{"export_dir": cfg.ExportDir, "caddy_snippet": snippet}
	return r.finish(), nil
}

// stepExport is "Where the list is served" (spec §1.1a step 5): the export folder's files and
// whether the existing web server serves the latest list yet.
func (s *Server) stepExport(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	id := ws.ServerID
	if id == "" {
		r.add("existing", "Existing server", levelFail, "describe the existing server first")
		return r.finish(), nil
	}
	cfg, err := s.st.LoadServer(id)
	if err != nil {
		return r, err
	}
	ls, err := creator.LoadListState(s.st)
	if err != nil {
		return r, err
	}
	if ls.Seq == 0 && !ws.check {
		s.publishInto(&r)
	}
	var files []string
	for _, f := range []string{"servers.json", "info.json"} {
		if fileExists(filepath.Join(cfg.ExportDir, f)) {
			files = append(files, f)
		}
	}
	if len(files) < 2 {
		r.add("export", "Export folder", levelFail, "servers.json and info.json are not in "+cfg.ExportDir+" yet")
	} else {
		r.add("export", "Export folder", levelOK, cfg.ExportDir+" holds servers.json, info.json and the modules")
	}
	snippet, _ := creator.CaddySnippet(cfg.ExportDir)
	served := s.servedListMatches(ctx, ls.ListURLs)
	for _, u := range sortedKeys(served) {
		err := served[u]
		if err != nil {
			r.add("served", "Served at "+u, levelWarn, err.Error()+". Add the snippet to the web server (or upload the export folder), then check again.")
		} else {
			r.add("served", "Served at "+u, levelOK, "the latest list")
		}
	}
	r.Data = map[string]any{"export_dir": cfg.ExportDir, "caddy_snippet": snippet, "list_urls": ls.ListURLs}
	return r.finish(), nil
}

// servedListMatches fetches each list URL (through the safe client) and compares it with the
// latest published list.
func (s *Server) servedListMatches(ctx context.Context, urls []string) map[string]error {
	out := map[string]error{}
	latest, _, err := creator.LatestPublished(s.st)
	if err != nil {
		for _, u := range urls {
			out[u] = errors.New("nothing published yet")
		}
		return out
	}
	want, _ := latest.PayloadBytes()
	c := s.cfg.SafeClient()
	for _, u := range urls {
		out[u] = func() error {
			rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(rctx, http.MethodGet, u, nil)
			if err != nil {
				return err
			}
			resp, err := c.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("the web server answered %d", resp.StatusCode)
			}
			b, err := io.ReadAll(io.LimitReader(resp.Body, hostproto.MaxListBytes*2))
			if err != nil {
				return err
			}
			env, err := hostproto.UnmarshalEnvelope(b)
			if err != nil {
				return err
			}
			got, err := env.PayloadBytes()
			if err != nil || !bytes.Equal(got, want) {
				return errors.New("it serves an older list")
			}
			return nil
		}()
	}
	return out
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
