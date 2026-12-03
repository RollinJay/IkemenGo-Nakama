package creator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Check line states.
const (
	CheckOK   = "ok"
	CheckWarn = "warn" // allowed, shown yellow (an unusual port, a newer settings digest)
	CheckFail = "fail"
)

// InfoMaxAge is how old a host's signed info.json may be (§1.4 step 1.3).
const InfoMaxAge = 2 * time.Hour

// CheckLine is one line of an approval report.
type CheckLine struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  string `json:"state"` // CheckOK, CheckWarn or CheckFail
	Detail string `json:"detail,omitempty"`
}

// ApprovalReport is what CheckReply found about a reply code (§1.4). Values under Info are
// reported by the host itself (self-reported, §6.2 2(a)).
type ApprovalReport struct {
	// OK: every check passed (warnings allowed); the host can be added.
	OK bool `json:"ok"`
	// NameReserved: the operator or server name uses a reserved word or the creator's name.
	// It is the only failure when OK is false and NameOnly is true: AcceptReply with
	// allowNames adds the host anyway ("allow this name").
	NameReserved bool                  `json:"name_reserved"`
	NameOnly     bool                  `json:"name_only"`
	Reply        *hostproto.Reply      `json:"reply,omitempty"`
	Invite       *InviteRecord         `json:"invite,omitempty"`    // with the creator's private note
	HostCode     *HostCodeRecord       `json:"host_code,omitempty"` // for a reply to a host code (its code left out)
	Info         *hostproto.ServerInfo `json:"info,omitempty"`      // reported by the host
	RTT          time.Duration         `json:"rtt_ns"`
	Lines        []CheckLine           `json:"lines"`
	// ReplyDigest identifies the reply code this report is about (ReplyDigest): accepting a
	// host's request with it refuses a request the host replaced after this check.
	ReplyDigest string `json:"reply_digest"`
}

func (r *ApprovalReport) add(id, label, state, detail string) {
	r.Lines = append(r.Lines, CheckLine{ID: id, Label: label, State: state, Detail: detail})
}

func (r *ApprovalReport) failed(exceptNames bool) bool {
	for _, l := range r.Lines {
		if l.State == CheckFail && !(exceptNames && l.ID == "names") {
			return true
		}
	}
	return false
}

// CheckReply runs every approval check on a reply code (§1.4 step 1): the code decodes, its
// self-signature and fields are valid (Reply.Validate limits, publish consent), it answers an
// open, unexpired invite of this list with the invite's (or the current) settings, and its
// server id, host and (host key, id) pair are new to the list; then, only when all that
// passed, the remote checks through p (healthcheck over TLS, the signed info.json and its
// values and age, the server key, the RTT). The error is for local failures only; problems
// with the reply are lines of the report.
func CheckReply(ctx context.Context, st *store.Store, code string, p probe.Prober) (ApprovalReport, error) {
	rep := ApprovalReport{ReplyDigest: ReplyDigest(code)}
	env, err := hostproto.DecodeCode(code)
	if err != nil || env.Format != hostproto.KindReply {
		detail := "not a reply code"
		if err != nil {
			detail = err.Error()
		}
		rep.add("decode", "The code decodes", CheckFail, detail)
		return rep, nil
	}
	rep.add("decode", "The code decodes", CheckOK, "")
	reply, err := hostproto.OpenReply(env)
	nameErr := error(nil)
	switch {
	case errors.Is(err, hostproto.ErrReservedName):
		nameErr = err
	case err != nil:
		rep.add("reply", "Signed by its host key, fields valid, consent given", CheckFail, err.Error())
		return rep, nil
	}
	rep.Reply = &reply
	rep.add("reply", "Signed by its host key, fields valid, consent given", CheckOK, "")

	mu.Lock()
	ls, err := loadList(st)
	var invites []InviteRecord
	var codes []HostCodeRecord
	if err == nil {
		invites, err = loadInvites(st)
	}
	if err == nil {
		codes, err = loadHostCodes(st)
	}
	mu.Unlock()
	if err != nil {
		return rep, err
	}

	// What the reply answers: an invite, or a host code (an hc_ id).
	now := time.Now()
	var (
		found    bool     // the invite or host code was made here
		serverID string   // the creator server whose settings it carries
		digests  []string // the settings digests it handed out
	)
	if hostproto.IsHostCodeID(reply.InviteID) {
		const label = "Answers an open host code"
		i := slices.IndexFunc(codes, func(r HostCodeRecord) bool { return r.ID == reply.InviteID })
		if i < 0 {
			rep.add("invite", label, CheckFail, "no host code "+reply.InviteID+" was made here")
		} else {
			hc := codes[i]
			hc.Code = "" // reports are shown and logged: never the code itself
			hc.Status = hc.state(now)
			rep.HostCode = &hc
			found, serverID, digests = true, hc.ServerID, hc.MintedDigests
			switch hc.Status {
			case HostCodeCancelled:
				rep.add("invite", label, CheckFail, "the host code was cancelled")
			case HostCodeExpired:
				rep.add("invite", label, CheckFail, "the host code expired on "+hc.ExpiresAt.UTC().Format(time.RFC3339))
			case HostCodeUsedUp:
				rep.add("invite", label, CheckFail, fmt.Sprintf("the host code was used %d of %d times", len(hc.UsedBy), hc.MaxUses))
			default:
				rep.add("invite", label, CheckOK, fmt.Sprintf("note: %s (%d of %d uses left)", hc.Note, hc.UsesLeft(), hc.MaxUses))
			}
			if len(hc.Regions) > 0 {
				ids := make([]string, len(hc.Regions))
				for k, r := range hc.Regions {
					ids[k] = r.ID
				}
				if hc.allowsRegion(reply.Server.Region) {
					rep.add("invite_region", "In the host code's regions", CheckOK, reply.Server.Region)
				} else {
					rep.add("invite_region", "In the host code's regions", CheckFail,
						"the host code is only for "+strings.Join(ids, ", ")+", but the server says "+reply.Server.Region)
				}
			}
		}
	} else {
		idx := slices.IndexFunc(invites, func(r InviteRecord) bool { return r.InviteID == reply.InviteID })
		switch {
		case idx < 0:
			rep.add("invite", "Answers an open invite", CheckFail, "no invite "+reply.InviteID+" was made here")
		default:
			inv := invites[idx]
			rep.Invite = &inv
			found, serverID, digests = true, inv.ServerID, []string{inv.SettingsDigest}
			switch {
			case inv.Status == InviteUsed:
				rep.add("invite", "Answers an open invite", CheckFail, "the invite was already used")
			case inv.Status == InviteRevoked:
				rep.add("invite", "Answers an open invite", CheckFail, "the invite was revoked")
			case now.After(inv.ExpiresAt):
				rep.add("invite", "Answers an open invite", CheckFail, "the invite expired on "+inv.ExpiresAt.UTC().Format(time.RFC3339))
			default:
				rep.add("invite", "Answers an open invite", CheckOK, "note: "+inv.Note)
			}
			// The volunteer's app keeps a locked region, but a changed app or a hand-made reply
			// would not, so the creator checks it too.
			if inv.Region.Locked {
				if reply.Server.Region == inv.Region.ID {
					rep.add("invite_region", "In the invite's region", CheckOK, inv.Region.ID)
				} else {
					rep.add("invite_region", "In the invite's region", CheckFail,
						"the invite is only for region "+inv.Region.ID+", but the server says "+reply.Server.Region)
				}
			}
		}
	}
	if reply.ListID == ls.ListID {
		rep.add("list_id", "For this game's list", CheckOK, "")
	} else {
		rep.add("list_id", "For this game's list", CheckFail, "the reply is for list "+reply.ListID)
	}

	// Settings: the ones the invite or code handed out, or the creator's current ones.
	var gs hostproto.GameSettings
	var currentRaw []byte
	if found {
		raw, cur, err := st.Settings(serverID)
		if err != nil {
			return rep, err
		}
		gs, currentRaw = cur, raw
		switch {
		case reply.SettingsDigest == hostproto.SettingsDigest(raw):
			rep.add("settings", "Same game settings", CheckOK, "")
		case slices.Contains(digests, reply.SettingsDigest):
			rep.add("settings", "Same game settings", CheckWarn, "the invite's settings; the host follows the newer ones automatically")
		default:
			rep.add("settings", "Same game settings", CheckFail, "the reply's settings digest matches neither the invite nor the current settings")
		}
	}

	// Names: reserved words and the creator's own name.
	if nameErr == nil && gs.CreatorName != "" {
		nameErr = reply.CheckNames(gs.CreatorName)
	}
	if nameErr != nil {
		rep.NameReserved = true
		rep.add("names", "Operator and server name", CheckFail, nameErr.Error()+` (tick "allow this name" to add it anyway)`)
	} else {
		rep.add("names", "Operator and server name", CheckOK, reply.Operator+": "+reply.Server.Name)
	}

	// Uniqueness in the list (own servers included).
	cur, err := buildList(st, ls)
	if err != nil && !errors.Is(err, ErrNoDefaultServer) {
		return rep, err
	}
	all := cur.Servers
	if errors.Is(err, ErrNoDefaultServer) {
		all = ls.Entries
	}
	host := strings.ToLower(reply.Server.Host)
	idTaken, hostTaken, pairTaken := false, false, false
	for _, e := range all {
		idTaken = idTaken || e.ID == reply.Server.ID
		hostTaken = hostTaken || strings.ToLower(e.Host) == host
		pairTaken = pairTaken || (e.ID == reply.Server.ID && e.HostKey == reply.HostKey)
	}
	switch {
	case pairTaken:
		rep.add("unique", "New to the list", CheckFail, "this host key and server id are already listed")
	case idTaken:
		rep.add("unique", "New to the list", CheckFail, "the server id "+reply.Server.ID+" is already listed")
	case hostTaken:
		rep.add("unique", "New to the list", CheckFail, "the host "+reply.Server.Host+" is already listed")
	default:
		rep.add("unique", "New to the list", CheckOK, "")
	}

	// The remote checks run only for a reply that matches an open invite of this list.
	if rep.failed(true) {
		rep.add("remote", "Remote checks", CheckFail, "skipped: fix the problems above first")
		rep.OK = false
		rep.NameOnly = false
		return rep, nil
	}
	if p == nil {
		return rep, errors.New("creator: no prober")
	}
	hostKey, _ := hostproto.ParsePublicKey(reply.HostKey) // OpenReply parsed it
	res, err := p.Check(ctx, reply.Server.Host, reply.Server.Port, reply.Server.ServerKey, hostKey)
	if err != nil {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		rep.add("port", "Address and port allowed", CheckFail, err.Error())
		rep.OK = false
		return rep, nil
	}
	if res.PortWarning != "" {
		rep.add("port", "Address and port allowed", CheckWarn, res.PortWarning)
	} else {
		rep.add("port", "Address and port allowed", CheckOK, "")
	}
	if res.HealthOK {
		rep.add("healthcheck", "Reachable over HTTPS (/healthcheck)", CheckOK, "")
	} else {
		rep.add("healthcheck", "Reachable over HTTPS (/healthcheck)", CheckFail, res.HealthError)
	}
	if res.Info == nil {
		rep.add("info", "Signed info.json (reported by the host)", CheckFail, res.InfoError)
	} else {
		rep.Info = res.Info
		want := expectedInfo{
			ServerID: reply.Server.ID, Host: reply.Server.Host, ListID: ls.ListID, Game: gs.Game,
			Build: gs.Build, Region: reply.Server.Region, SettingsDigest: reply.SettingsDigest,
			ModulesDigest: gs.Modules.Digest, NakamaVersion: gs.NakamaVersion,
		}
		if found && slices.Contains(digests, reply.SettingsDigest) && reply.SettingsDigest != hostproto.SettingsDigest(currentRaw) {
			// The host runs the invite's settings: their game, build and modules are what
			// it should report; the field-by-field follow-up happens through the list.
			want.Game, want.Build, want.ModulesDigest, want.NakamaVersion = "", "", "", ""
		}
		if diffs := want.compare(*res.Info); len(diffs) > 0 {
			rep.add("info", "Signed info.json (reported by the host)", CheckFail, strings.Join(diffs, "; "))
		} else {
			rep.add("info", "Signed info.json (reported by the host)", CheckOK, "")
		}
		age := now.Sub(res.Info.SignedAt)
		switch {
		case age > InfoMaxAge:
			rep.add("info_age", "info.json is recent", CheckFail, fmt.Sprintf("signed %s ago (at most 2 hours)", age.Round(time.Minute)))
		case age < -10*time.Minute:
			rep.add("info_age", "info.json is recent", CheckWarn, "signed in the future; check the clocks")
		default:
			rep.add("info_age", "info.json is recent", CheckOK, "")
		}
	}
	switch res.Key {
	case probe.KeyOK:
		rep.add("server_key", "Server key accepted", CheckOK, "")
	default:
		detail := res.KeyError
		if detail == "" {
			detail = "no answer"
		}
		rep.add("server_key", "Server key accepted", CheckFail, detail)
	}
	rep.RTT = res.RTT
	rep.add("rtt", "Round trip", CheckOK, res.RTT.Round(time.Millisecond).String())
	rep.OK = !rep.failed(false)
	rep.NameOnly = !rep.OK && rep.NameReserved && !rep.failed(true)
	return rep, nil
}

// expectedInfo holds the values a host's info.json must report ("" skips a field).
type expectedInfo struct {
	ServerID, Host, ListID, Game, Build, Region, SettingsDigest, ModulesDigest, NakamaVersion string
}

func (w expectedInfo) compare(x hostproto.ServerInfo) []string {
	var diffs []string
	check := func(name, want, got string) {
		if want != "" && !strings.EqualFold(want, got) {
			diffs = append(diffs, fmt.Sprintf("%s is %q, expected %q", name, got, want))
		}
	}
	check("server_id", w.ServerID, x.ServerID)
	check("host", w.Host, x.Host)
	check("list_id", w.ListID, x.ListID)
	check("game", w.Game, x.Game)
	check("build", w.Build, x.Build)
	check("region", w.Region, x.Region)
	check("settings_digest", w.SettingsDigest, x.SettingsDigest)
	check("modules_digest", w.ModulesDigest, x.ModulesDigest)
	check("nakama_version", w.NakamaVersion, x.NakamaVersion)
	return diffs
}

// AcceptReply re-runs CheckReply and, when it passed (a reserved name only with allowNames),
// adds the host to the list (status active), marks the invite used (for a host code: adds the
// server to its used_by and marks the host's pending request approved) and publishes. It
// returns the published list.
func AcceptReply(ctx context.Context, st *store.Store, code string, p probe.Prober, allowNames bool) (hostproto.ServerList, error) {
	rep, err := CheckReply(ctx, st, code, p)
	if err != nil {
		return hostproto.ServerList{}, err
	}
	if !rep.OK && !(allowNames && rep.NameOnly) {
		var bad []string
		for _, l := range rep.Lines {
			if l.State == CheckFail {
				bad = append(bad, l.Label+": "+l.Detail)
			}
		}
		return hostproto.ServerList{}, fmt.Errorf("creator: the reply did not pass the checks: %s", strings.Join(bad, "; "))
	}
	r := rep.Reply
	entry := hostproto.ServerEntry{
		ID: r.Server.ID, Name: r.Server.Name, Region: r.Server.Region, RegionLabel: r.Server.RegionLabel,
		Host: r.Server.Host, Port: r.Server.Port, SSL: true, ServerKey: r.Server.ServerKey,
		Operator: r.Operator, HostKey: r.HostKey, AddedAt: time.Now().UTC().Truncate(time.Second),
		Status: hostproto.StatusActive,
	}
	mu.Lock()
	err = func() error {
		ls, err := loadList(st)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(ls.Entries, func(e hostproto.ServerEntry) bool { return e.ID == entry.ID }) {
			return errors.New("creator: the server id was listed meanwhile")
		}
		if len(ls.Entries)+1 >= hostproto.MaxListEntries {
			return fmt.Errorf("creator: the list holds at most %d servers", hostproto.MaxListEntries)
		}
		if hostproto.IsHostCodeID(r.InviteID) {
			// A host code: one more use (never used up outright), and its pending request
			// from this host is approved.
			codes, err := loadHostCodes(st)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(codes, func(x HostCodeRecord) bool { return x.ID == r.InviteID })
			if i < 0 {
				return ErrNoHostCode
			}
			if err := codes[i].closedErr(time.Now()); err != nil {
				return fmt.Errorf("creator: %w", err)
			}
			if !codes[i].allowsRegion(r.Server.Region) {
				return errors.New("creator: the host code is not for this region")
			}
			codes[i].UsedBy = append(codes[i].UsedBy, entry.ID)
			ls.Entries = append(ls.Entries, entry)
			if err := saveList(st, ls); err != nil {
				return err
			}
			if err := saveHostCodes(st, codes); err != nil {
				return err
			}
			return markApproved(st, r.InviteID, r.HostKey, r.Server.ID, entry.AddedAt)
		}
		invites, err := loadInvites(st)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(invites, func(x InviteRecord) bool { return x.InviteID == r.InviteID })
		if i < 0 || invites[i].Status != InviteOpen {
			return errors.New("creator: the invite is no longer open")
		}
		ls.Entries = append(ls.Entries, entry)
		invites[i].Status, invites[i].UsedBy = InviteUsed, entry.ID
		if err := saveList(st, ls); err != nil {
			return err
		}
		return saveInvites(st, invites)
	}()
	mu.Unlock()
	if err != nil {
		return hostproto.ServerList{}, err
	}
	return Publish(st)
}

// SetHostStatus pauses, resumes or removes a regional host (status "active", "paused" or
// "removed") and publishes the list again (§1.4 step 3). The creator's own servers are not
// changed here. When publishing fails the change is kept and the publisher job retries.
func SetHostStatus(st *store.Store, serverID, status string) error {
	switch status {
	case HostActive, HostPaused, HostRemoved:
	default:
		return fmt.Errorf("creator: unknown host status %q", status)
	}
	mu.Lock()
	err := func() error {
		ls, err := loadList(st)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(ls.Entries, func(e hostproto.ServerEntry) bool { return e.ID == serverID })
		if i < 0 {
			if serverID == ls.DefaultServer {
				return errors.New("creator: the default server is the creator's own; stop it instead")
			}
			return fmt.Errorf("creator: no regional host %q in the list", serverID)
		}
		if status == HostRemoved {
			ls.Removed = append(ls.Removed, RemovedEntry{ServerEntry: ls.Entries[i], RemovedAt: time.Now().UTC().Truncate(time.Second)})
			ls.Entries = slices.Delete(ls.Entries, i, i+1)
		} else {
			ls.Entries[i].Status = status
		}
		return saveList(st, ls)
	}()
	mu.Unlock()
	if err != nil {
		return err
	}
	_, err = Publish(st)
	return err
}
