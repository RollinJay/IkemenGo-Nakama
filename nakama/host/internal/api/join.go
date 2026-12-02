package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// stepInvite is "Paste the code" (spec §1.3 step 1): the typed fingerprint first, then the
// invite's signature, the creator's list and the modules.
func (s *Server) stepInvite(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	sum, err := regional.ParseInvite(ctx, s.cfg.SafeClient(), a.Invite, a.FingerprintPrefix)
	if err != nil {
		if errors.Is(err, hostproto.ErrFingerprint) {
			r.add("fingerprint", "Creator fingerprint", levelFail, "This code was not made by the person whose fingerprint you typed.")
		} else {
			r.addErr("invite", "Invite code", err)
		}
		ws.Join = nil
		return r.finish(), nil
	}
	inv, gs := sum.Invite, sum.Settings
	ws.Join = &JoinNote{ListID: inv.ListID, Game: gs.Game, Build: gs.Build, Title: gs.Title, CreatorName: gs.CreatorName,
		NakamaVersion: gs.NakamaVersion, RegionID: inv.Region.ID, RegionLabel: inv.Region.Label, RegionLocked: inv.Region.Locked,
		Fingerprint: sum.Fingerprint, Official: sum.Official}
	addSummaryChecks(sum, &r)
	r.Data = sum
	return r.finish(), nil
}

func addSummaryChecks(sum regional.InviteSummary, r *StepResult) {
	r.add("fingerprint", "Creator fingerprint", levelOK, "matches "+sum.Fingerprint)
	if sum.List != nil {
		r.add("list", "The creator's signed list", levelOK, fmt.Sprintf("checked: %d server(s) in the list", len(sum.List.Servers)))
	} else {
		r.add("list", "The creator's signed list", levelWarn, sum.ListWarning)
	}
	switch {
	case sum.ModulesError != "":
		r.add("modules", "Server modules", levelFail, sum.ModulesError)
	case sum.Official:
		detail := "official IKEMEN GO fork modules"
		if sum.OfficialTag != "" {
			detail += " (" + sum.OfficialTag + ")"
		}
		r.add("modules", "Server modules", levelOK, detail)
	default:
		r.add("modules", "Server modules", levelWarn, "custom modules: they run as code on this computer. Review the changes and accept them to continue.")
	}
	for _, p := range sum.RankingProblems {
		r.add("ranking", "Ranking settings", levelWarn, p)
	}
}

// stepServer is "Your server" (spec §1.3 step 3).
func (s *Server) stepServer(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	if ws.Join == nil {
		r.add("invite", "Invite code", levelFail, "paste the invite code first")
		return r.finish(), nil
	}
	a := &ws.Answers
	j := ws.Join
	if a.Region == "" || j.RegionLocked {
		if a.Region != "" && a.Region != j.RegionID {
			r.add("region", "Region", levelFail, "the creator locked the region to "+j.RegionID)
		}
		a.Region = j.RegionID
	}
	if a.RegionLabel == "" {
		a.RegionLabel = j.RegionLabel
	}
	if a.ServerID == "" {
		a.ServerID = strings.ReplaceAll(j.Game, "_", "-") + "-" + a.Region
	}
	if a.ServerName == "" {
		a.ServerName = j.Title + " (" + a.RegionLabel + ")"
	}
	if !hostproto.ValidRegionID(a.Region) {
		r.add("region", "Region", levelFail, "lower-case letters, digits and '-' (1-16)")
	}
	if !printable(a.RegionLabel, 1, 32) {
		r.add("region_label", "Region name", levelFail, "1-32 plain characters")
	}
	if !hostproto.ValidServerID(a.ServerID) {
		r.add("server_id", "Server id", levelFail, "lower-case letters, digits and '-' (1-32)")
	}
	if !printable(a.ServerName, 1, 64) {
		r.add("server_name", "Server name", levelFail, "1-64 plain characters")
	}
	if !printable(a.Operator, 1, 32) {
		r.add("operator", "Your public name", levelFail, "1-32 plain characters (players and the creator see it)")
	} else {
		low := strings.ToLower(a.Operator + " " + a.ServerName)
		for _, w := range append(append([]string{}, hostproto.ReservedWords...), strings.ToLower(j.CreatorName)) {
			if w != "" && strings.Contains(low, w) {
				r.add("operator", "Your public name", levelWarn, fmt.Sprintf("%q is reserved; the creator must allow it", w))
				break
			}
		}
	}
	r.add("server", "Your server", levelOK, fmt.Sprintf("%s: %s, region %s (%s), run by %s", a.ServerID, a.ServerName, a.Region, a.RegionLabel, a.Operator))
	r.Data = map[string]any{"server_id": a.ServerID, "region": a.Region, "region_label": a.RegionLabel, "server_name": a.ServerName}
	return r.finish(), nil
}

// stepJoinStart sets the regional server up from the invite and starts it (spec §1.3 step 6).
func (s *Server) stepJoinStart(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	if ws.Join == nil || a.Public.Host == "" {
		r.add("setup", "Server set up", levelFail, "finish the invite and public name steps first")
		return r.finish(), nil
	}
	if ws.check {
		s.checkStarted(ctx, ws.ServerID, &r)
		return r.finish(), nil
	}
	id := ws.ServerID
	if id == "" {
		cfg, err := s.setupFromInvite(ctx, a)
		if err != nil {
			switch {
			case errors.Is(err, regional.ErrCustomModules):
				r.add("modules", "Server modules", levelFail, "review the custom modules and accept them first")
			case errors.Is(err, regional.ErrDifferentCreator):
				r.add("creator", "Creator key", levelFail, err.Error())
			default:
				r.addErr("setup", "Server set up", err)
			}
			return r.finish(), nil
		}
		id = cfg.ID
		ws.ServerID = id
	} else if !s.rerunJoinStart(ctx, id, a, &r) {
		return r.finish(), nil
	}
	r.add("setup", "Server set up", levelOK, id+": settings verified and modules bundle checked")
	s.EnsureJobs()
	s.startAndCheck(ctx, id, &r)
	return r.finish(), nil
}

// rerunJoinStart is Start pressed again once the server exists: the answers changed since
// (server name, public name, region name, public address) are saved like a repeated setup
// from the same invite, and a running server is stopped first when its public address
// changed, so the start that follows serves the new address. false when the step must stop.
func (s *Server) rerunJoinStart(ctx context.Context, id string, a Answers, r *StepResult) bool {
	before, err := s.st.LoadServer(id)
	if err != nil {
		r.addErr("setup", "Server set up", err)
		return false
	}
	if a.ServerID != id {
		r.add("server_id", "Server id", levelFail, "this server was already set up as "+id+"; its id cannot change. Put "+id+" back in Your server, or start a new setup.")
		return false
	}
	_, ok, err := s.sameInviteServer(a)
	if err != nil {
		r.addErr("setup", "Server set up", err)
		return false
	}
	if !ok {
		r.add("invite", "Invite code", levelFail, "this server was already set up from another invite code. Paste the code you used first, or start a new setup.")
		return false
	}
	after, err := s.st.LoadServer(id)
	if err != nil {
		r.addErr("setup", "Server set up", err)
		return false
	}
	if (before.PublicHost != after.PublicHost || before.PublicPort != after.PublicPort) && s.cfg.Live && s.cfg.Sup != nil {
		if err := s.cfg.Sup.StopServer(id); err != nil {
			r.addErr("start", "Server started", err)
			return false
		}
	}
	return true
}

// setupFromInvite runs regional.SetupFromInvite with the answers, then applies fixed ports.
func (s *Server) setupFromInvite(ctx context.Context, a Answers) (store.ServerConfig, error) {
	if cfg, ok, err := s.sameInviteServer(a); err != nil || ok {
		return cfg, err
	}
	ja := regional.JoinAnswers{ServerID: a.ServerID, Region: a.Region, RegionLabel: a.RegionLabel, ServerName: a.ServerName,
		Operator: a.Operator, PublicHost: a.Public.Host, PublicPort: a.Public.Port,
		AcceptCustomModules: a.AcceptCustomModules, PublishConsent: a.PublishConsent}
	cfg, err := regional.SetupFromInvite(ctx, s.st, a.Invite, a.FingerprintPrefix, ja)
	if err != nil {
		return cfg, err
	}
	if a.Ports.NakamaAPI != 0 || a.Ports.Postgres != 0 {
		if a.Ports.NakamaAPI != 0 {
			cfg.Ports.NakamaAPI, cfg.Ports.NakamaConsole = a.Ports.NakamaAPI, a.Ports.NakamaAPI+1
		}
		if a.Ports.Postgres != 0 {
			cfg.Ports.Postgres = a.Ports.Postgres
		}
		if err := s.st.SaveServer(cfg); err != nil {
			return cfg, err
		}
	}
	return cfg, SyncBundle(s.st, cfg.ID)
}

// sameInviteServer makes the join setup idempotent: when the server already exists here,
// set up from the same invite, its public name and names are updated from the answers instead
// of failing ("a server already exists"). ok reports that case.
func (s *Server) sameInviteServer(a Answers) (store.ServerConfig, bool, error) {
	cfg, err := s.st.LoadServer(a.ServerID)
	if err != nil || cfg.Role != store.RoleRegional || cfg.Creator == nil {
		return cfg, false, nil
	}
	env, err := hostproto.DecodeCode(a.Invite)
	if err != nil {
		return cfg, false, nil
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		return cfg, false, nil
	}
	var head struct {
		InviteID string `json:"invite_id"`
		ListID   string `json:"list_id"`
	}
	if json.Unmarshal(payload, &head) != nil || head.InviteID != cfg.Creator.InviteID || head.ListID != cfg.Creator.ListID {
		return cfg, false, nil
	}
	// The same checks as the first setup, before anything is saved: the reply code and
	// info.json must keep working with the new values.
	if err := regional.CheckJoinNames(s.st, cfg.ID, a.ServerName, a.Operator, a.RegionLabel, a.Public.Host, a.Public.Port); err != nil {
		return cfg, true, badRequest("%s", strings.TrimPrefix(err.Error(), "regional: "))
	}
	if a.Public.Host != "" {
		cfg.PublicHost = a.Public.Host
		cfg.PublicPort = a.Public.Port
		if cfg.PublicPort == 0 {
			cfg.PublicPort = 443
		}
	}
	if a.Operator != "" {
		cfg.Operator = a.Operator
	}
	if a.RegionLabel != "" {
		cfg.RegionLabel = a.RegionLabel
	}
	if err := s.st.SaveServer(cfg); err != nil {
		return cfg, true, err
	}
	if err := regional.SetServerName(s.st, cfg.ID, a.ServerName); err != nil {
		return cfg, true, err
	}
	return cfg, true, SyncBundle(s.st, cfg.ID)
}

// stepReply is "Reply code" (spec §1.3 step 8): only after the consent tick.
func (s *Server) stepReply(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	if ws.ServerID == "" {
		r.add("server", "Your server", levelFail, "set up and start the server first")
		return r.finish(), nil
	}
	if !ws.Answers.PublishConsent {
		r.add("consent", "Your agreement", levelFail, "tick the box: the reply code is only made with your agreement")
		return r.finish(), nil
	}
	if ws.check {
		r.add("consent", "Your agreement", levelOK, "the reply code is made when you press Make my reply code")
		return r.finish(), nil
	}
	code, err := s.replyCode(ws.ServerID, ws.Answers.PublishConsent)
	if err != nil {
		r.addErr("reply", "Reply code", err)
		return r.finish(), nil
	}
	name := "the creator"
	if ws.Join != nil && ws.Join.CreatorName != "" {
		name = ws.Join.CreatorName
	}
	r.add("reply", "Reply code", levelOK, "Send this code to "+name+". You'll see 'Approved' here when they add you.")
	r.Data = map[string]any{"code": code, "creator_name": name}
	return r.finish(), nil
}

func (s *Server) replyCode(id string, consent bool) (string, error) {
	if consent {
		if err := regional.SetPublishConsent(s.st, id, true); err != nil {
			return "", err
		}
	}
	return regional.Reply(s.st, id)
}

// joinParse is POST /api/join/parse {code, fingerprint_prefix}: the invite summary.
func (s *Server) joinParse(r *http.Request) (any, error) {
	var in struct {
		Code   string `json:"code"`
		Prefix string `json:"fingerprint_prefix"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 2*time.Minute)
	defer cancel()
	sum, err := regional.ParseInvite(ctx, s.cfg.SafeClient(), in.Code, in.Prefix)
	if errors.Is(err, hostproto.ErrFingerprint) {
		return nil, errf(http.StatusBadRequest, "fingerprint", "This code was not made by the person whose fingerprint you typed.")
	}
	return sum, err
}

// joinSetup is POST /api/join/setup {code, fingerprint_prefix, ...JoinAnswers}: the regional
// server set up from the invite (and started when the supervisor runs).
func (s *Server) joinSetup(r *http.Request) (any, error) {
	var in struct {
		Code   string `json:"code"`
		Prefix string `json:"fingerprint_prefix"`
		regional.JoinAnswers
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 10*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	a := Answers{Invite: in.Code, FingerprintPrefix: in.Prefix, ServerID: in.ServerID, Region: in.Region,
		RegionLabel: in.RegionLabel, ServerName: in.ServerName, Operator: in.Operator,
		Public: PublicAnswers{Host: in.PublicHost, Port: in.PublicPort}, AcceptCustomModules: in.AcceptCustomModules,
		PublishConsent: in.PublishConsent}
	cfg, err := s.setupFromInvite(ctx, a)
	if err != nil {
		return nil, err
	}
	var res StepResult
	s.EnsureJobs()
	s.startAndCheck(ctx, cfg.ID, &res)
	return map[string]any{"server": cfg, "checks": res.finish().Checks}, nil
}

// joinConsent is POST /api/join/consent {server, consent}: the volunteer's tick "my server's
// address will be listed for every player" (the reply code needs it).
func (s *Server) joinConsent(r *http.Request) (any, error) {
	var in struct {
		Server  string `json:"server"`
		Consent bool   `json:"consent"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if _, err := s.serverConfig(in.Server); err != nil {
		return nil, err
	}
	return nil, regional.SetPublishConsent(s.st, in.Server, in.Consent)
}

// joinReply is GET /api/join/reply?server=: the reply code again.
func (s *Server) joinReply(r *http.Request) (any, error) {
	id := r.URL.Query().Get("server")
	if _, err := s.serverConfig(id); err != nil {
		return nil, err
	}
	code, err := regional.Reply(s.st, id)
	if err != nil {
		return nil, err
	}
	return map[string]string{"code": code}, nil
}

// replaceCreator is POST /api/join/replace-creator {server, code, fingerprint, confirm}
// (spec §6.2 5): the full new fingerprint and the word REPLACE.
func (s *Server) replaceCreator(r *http.Request) (any, error) {
	var in struct {
		Server      string `json:"server"`
		Code        string `json:"code"`
		Fingerprint string `json:"fingerprint"`
		Confirm     string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if _, err := s.serverConfig(in.Server); err != nil {
		return nil, err
	}
	ctx, cancel := ctxFor(r, 2*time.Minute)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := regional.ReplaceCreator(ctx, s.st, in.Server, in.Code, in.Fingerprint, in.Confirm); err != nil {
		return nil, err
	}
	return nil, nil
}
