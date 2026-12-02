package regional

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
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// The creator's join service (internal/inbox) as a host sees it: every path is under the
// origin of one of the game's directory list URLs. Kept here so the host side does not import
// the creator's side.
const (
	JoinPrefix     = "/.well-known/ikemen/join/v1/"
	joinInvitePath = JoinPrefix + "invite"
	joinReqPath    = JoinPrefix + "request"
	joinStatusPath = JoinPrefix + "status/"
	// HostCodeHeader carries the host code; it is never put in a URL.
	HostCodeHeader = "Ikemen-Host-Code"
)

// Request statuses (the join service's answers).
const (
	RequestPending  = "pending"
	RequestApproved = "approved"
	RequestDeclined = "declined"
	RequestExpired  = "expired"
)

var (
	// ErrNoDirectory means the game folder's servers.json has no online list (the game's zip
	// was made without online lists): host codes cannot be checked, use an invite code.
	ErrNoDirectory = errors.New("this game's servers.json has no online list (the game's zip was made without online lists), so a host code cannot be checked with it. Ask the creator for an invite code instead")
	// ErrNoServersJSON means the folder holds no data/online/servers.json.
	ErrNoServersJSON = errors.New("no data/online/servers.json in this folder: pick the game's folder (the one with the game's program and its data folder), or the servers.json file itself")
	// ErrNotHostCodeServer means the server was set up from a pasted invite code: its reply
	// code goes to the creator by hand.
	ErrNotHostCodeServer = errors.New("this server was set up from an invite code, not a host code: send the reply code to the creator instead")
)

// maxServersJSON bounds the servers.json read from a game folder (it holds one signed list).
const maxServersJSON = 4 * hostproto.MaxEnvelopeBytes

var requestIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// HostCodeInfo is what a host code's invite adds to the summary.
type HostCodeInfo struct {
	CodeID string `json:"code_id"` // the invite id (hc_…), stable per host code
	Origin string `json:"origin"`  // the creator's site that answered (https://host[:port])
	// Regions limits the regions when the creator chose some (empty: any region).
	Regions []hostproto.InviteRegion `json:"regions,omitempty"`
}

// ServersJSONPath finds the game's servers.json: p is the game folder (data/online/servers.json
// inside it), a folder that holds servers.json, or the servers.json file itself (a VPS without
// the whole game).
func ServersJSONPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("choose the game's folder first")
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("the game folder cannot be read: %w", err)
	}
	if !fi.IsDir() {
		return p, nil
	}
	for _, c := range []string{filepath.Join(p, "data", "online", "servers.json"), filepath.Join(p, "servers.json")} {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, nil
		}
	}
	return "", ErrNoServersJSON
}

// ReadGameDirectory reads the "directory" of a game folder's servers.json (see
// ServersJSONPath): the game's list id, list URLs, root and recovery keys and min_seq.
func ReadGameDirectory(p string) (hostproto.Directory, error) {
	path, err := ServersJSONPath(p)
	if err != nil {
		return hostproto.Directory{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return hostproto.Directory{}, fmt.Errorf("servers.json cannot be read: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxServersJSON+1))
	if err != nil {
		return hostproto.Directory{}, fmt.Errorf("servers.json cannot be read: %w", err)
	}
	if len(b) > maxServersJSON {
		return hostproto.Directory{}, errors.New("this servers.json is too large to be a game's servers.json")
	}
	var file hostproto.ClientProfilesFile
	if err := json.Unmarshal(b, &file); err != nil {
		return hostproto.Directory{}, fmt.Errorf("this is not a game's servers.json: %v", err)
	}
	if file.Directory == nil {
		return hostproto.Directory{}, ErrNoDirectory
	}
	if err := file.Directory.Validate(); err != nil {
		return hostproto.Directory{}, fmt.Errorf("the online list in this servers.json is broken: %w", err)
	}
	return *file.Directory, nil
}

// HostInvite is an invite fetched with a host code and opened against the game's own keys.
type HostInvite struct {
	Code    string           // the IKH1-INV code
	Invite  hostproto.Invite // opened with OpenInviteTrusted
	Origin  string           // the creator's site that answered (https://host[:port])
	ListURL string           // the directory URL whose list verified
	List    hostproto.ServerList
}

// origins are the distinct https origins of the directory's list URLs, in order. Nothing that
// carries the host code goes anywhere else.
func origins(urls []string) []string {
	var out []string
	for _, u := range urls {
		o, err := originOf(u)
		if err == nil && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	return out
}

func originOf(u string) (string, error) {
	if _, err := safehttp.CheckURL(u); err != nil {
		return "", err
	}
	p, err := url.Parse(u)
	if err != nil {
		return "", safehttp.RedactURL(err)
	}
	return "https://" + p.Host, nil
}

// noRedirect is c that never follows a redirect: a request with the host code must reach the
// origin it was sent to and nothing else (safehttp clients refuse redirects already).
func noRedirect(c *http.Client) *http.Client {
	cc := *c
	cc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cc
}

// joinError is the join service's {"error": "..."} answer.
type joinError struct {
	Status int
	Msg    string
}

func (e *joinError) Error() string {
	if e.Msg != "" {
		return "the creator's server answered: " + e.Msg
	}
	return fmt.Sprintf("the creator's server answered %d", e.Status)
}

// final reports an answer that another origin of the same creator would give too (a wrong,
// closed or used-up code, too many tries): trying the next origin would only count more
// wrong tries.
func (e *joinError) final() bool {
	return e.Status == http.StatusForbidden || e.Status == http.StatusTooManyRequests || e.Status == http.StatusBadRequest
}

// joinCall sends one request to the join service at origin+path (code in the header when not
// "") and decodes a JSON answer with the wanted status into out.
func joinCall(ctx context.Context, c *http.Client, method, origin, path, code string, body any, want int, out any) error {
	u := origin + path
	if _, err := safehttp.CheckURL(u); err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return safehttp.RedactURL(err)
	}
	req.Header.Set("User-Agent", "ikemen-host/"+publicinfo.AppVersion)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if code != "" {
		req.Header.Set(HostCodeHeader, code)
	}
	resp, err := noRedirect(c).Do(req)
	if err != nil {
		return safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2*hostproto.MaxEnvelopeBytes+4096))
	if err != nil {
		return safehttp.RedactURL(err)
	}
	if resp.StatusCode != want {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(b, &e)
		return &joinError{Status: resp.StatusCode, Msg: plainLine(e.Error, 300)}
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("the creator's server gave an answer this app does not understand: %v", err)
	}
	return nil
}

// plainLine keeps a server's sentence printable and short.
func plainLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
	}
	return s
}

// FetchHostInvite gets the invite the creator's join service hands out for a host code, and
// trusts it only through the game's own keys (§5 of the host codes spec):
//
//   - the code is checked locally first (NormalizeHostCode);
//   - the game's directory gives the anchors (roots, recovery keys, list id, min_seq); its
//     snapshot, when it verifies, gives the roots learned up to the zip;
//   - for each directory URL in order, the creator's list is fetched from it and verified with
//     VerifyList (anchors and min_seq), which gives the current trusted roots; then the invite
//     is fetched from that URL's origin only, with the code in the Ikemen-Host-Code header
//     and no redirects;
//   - the invite is opened with OpenInviteTrusted against those anchors and that state: it
//     must be signed by a trusted root (or a publishing key one of them delegated), for this
//     list id, and name only trusted roots and the game's recovery keys.
//
// A wrong, closed or used-up code stops at the first answer (other origins are the same
// creator).
func FetchHostInvite(ctx context.Context, c *http.Client, dir hostproto.Directory, code string) (HostInvite, error) {
	return fetchHostInvite(ctx, c, dir, code, time.Now())
}

func fetchHostInvite(ctx context.Context, c *http.Client, dir hostproto.Directory, code string, now time.Time) (HostInvite, error) {
	canon, err := hostproto.NormalizeHostCode(code)
	if err != nil {
		return HostInvite{}, errors.New("this host code is not right: it looks like HOST-XXXX-XXXX-XXXX (letters and digits). Check it with the game's creator")
	}
	anchors, err := dir.Anchors()
	if err != nil {
		return HostInvite{}, fmt.Errorf("the online list in this servers.json is broken: %w", err)
	}
	if c == nil {
		c = HTTPClient()
	}
	// The roots the game learned up to its zip (keys.next in the snapshot).
	state := hostproto.TrustState{}
	if dir.Snapshot != nil {
		if _, st, err := hostproto.VerifyList(*dir.Snapshot, anchors, state, now); err == nil {
			state = st
		}
	}
	var problems []string
	for _, u := range dir.URLs {
		origin, err := originOf(u)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		_, l, st, err := fetchList(ctx, c, u, anchors, state, now)
		if err != nil {
			if ctx.Err() != nil {
				return HostInvite{}, ctx.Err()
			}
			problems = append(problems, origin+": the game's list: "+err.Error())
			continue
		}
		var out struct {
			Invite string `json:"invite"`
		}
		if err := joinCall(ctx, c, http.MethodGet, origin, joinInvitePath, canon, nil, http.StatusOK, &out); err != nil {
			var je *joinError
			if errors.As(err, &je) && je.final() {
				return HostInvite{}, err
			}
			if ctx.Err() != nil {
				return HostInvite{}, ctx.Err()
			}
			if errors.As(err, &je) && je.Status == http.StatusNotFound {
				err = errors.New("the creator's server does not take host codes")
			}
			problems = append(problems, origin+": "+err.Error())
			continue
		}
		env, err := hostproto.DecodeCode(out.Invite)
		if err != nil {
			return HostInvite{}, fmt.Errorf("the creator's server sent a broken invite: %w", err)
		}
		if env.Format != hostproto.KindInvite {
			return HostInvite{}, ErrNotInvite
		}
		inv, err := hostproto.OpenInviteTrusted(env, anchors, st, now)
		if err != nil {
			return HostInvite{}, err
		}
		if !hostproto.IsHostCodeID(inv.InviteID) {
			return HostInvite{}, errors.New("the creator's server sent an invite that is not for a host code")
		}
		gs, err := inv.GameSettings()
		if err != nil {
			return HostInvite{}, err
		}
		if l.Game != gs.Game {
			return HostInvite{}, fmt.Errorf("%w: the invite is for game %q, the game's list for %q", hostproto.ErrUntrustedInvite, gs.Game, l.Game)
		}
		return HostInvite{Code: out.Invite, Invite: inv, Origin: origin, ListURL: u, List: l}, nil
	}
	if len(problems) == 0 {
		problems = append(problems, "the game's servers.json names no list address")
	}
	return HostInvite{}, fmt.Errorf("the creator's server could not be reached: %s", strings.Join(problems, "; "))
}

// inviteAnchors are the anchors an opened invite names (as OpenInvite returns them).
func inviteAnchors(inv hostproto.Invite) hostproto.TrustAnchors {
	roots, _ := hostproto.ParsePublicKeys(inv.CreatorKeys)
	recovery, _ := hostproto.ParsePublicKeys(inv.RecoveryKeys)
	return hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: inv.ListID}
}

// ParseHostCode is ParseInvite for a host code: the game folder's directory and the code
// instead of a pasted invite and a typed fingerprint (FetchHostInvite), then the same summary
// (settings, the creator's list, modules, review).
func ParseHostCode(ctx context.Context, c *http.Client, gameFolder, code string) (InviteSummary, error) {
	tmp, err := os.MkdirTemp("", "ikemen-invite-")
	if err != nil {
		return InviteSummary{}, err
	}
	defer os.RemoveAll(tmp)
	return parseHostCode(ctx, c, gameFolder, code, filepath.Join(tmp, "bundle.tar.gz"), time.Now())
}

func parseHostCode(ctx context.Context, c *http.Client, gameFolder, code, bundlePath string, now time.Time) (InviteSummary, error) {
	dir, err := ReadGameDirectory(gameFolder)
	if err != nil {
		return InviteSummary{}, err
	}
	if c == nil {
		c = HTTPClient()
	}
	hi, err := fetchHostInvite(ctx, c, dir, code, now)
	if err != nil {
		return InviteSummary{}, err
	}
	sum, err := summarize(ctx, c, hi.Invite, inviteAnchors(hi.Invite), bundlePath, now)
	if err != nil {
		return sum, err
	}
	sum.HostCode = &HostCodeInfo{CodeID: hi.Invite.InviteID, Origin: hi.Origin, Regions: slices.Clone(hi.Invite.Regions)}
	sum.inviteCode = hi.Code
	return sum, nil
}

// SetupFromHostCode is SetupFromInvite for a host code: the game folder and the code instead
// of the invite and the fingerprint. The server remembers the code, its id and the creator's
// site, so SendRequest can send the request and the request job can follow it.
func SetupFromHostCode(ctx context.Context, st *store.Store, gameFolder, code string, a JoinAnswers) (store.ServerConfig, error) {
	tmp, err := os.MkdirTemp("", "ikemen-join-")
	if err != nil {
		return store.ServerConfig{}, err
	}
	defer os.RemoveAll(tmp)
	bundle := filepath.Join(tmp, "bundle.tar.gz")
	sum, err := parseHostCode(ctx, HTTPClient(), gameFolder, code, bundle, time.Now())
	if err != nil {
		return store.ServerConfig{}, err
	}
	canon, _ := hostproto.NormalizeHostCode(code) // fetchHostInvite checked it
	return setupFromSummary(st, sum, bundle, a, joinState{HostCode: canon, CodeID: sum.HostCode.CodeID, Origin: sum.HostCode.Origin})
}

// RequestState is a host code server's request as the dashboard shows it. The request id is
// a bearer secret for the status and is left out.
type RequestState struct {
	CodeID    string    `json:"code_id"`
	Origin    string    `json:"origin"`
	Sent      bool      `json:"sent"`
	Status    string    `json:"status,omitempty"` // pending, approved, declined, expired ("" before sending)
	Reason    string    `json:"reason,omitempty"` // the creator's reason for a decline
	SentAt    time.Time `json:"sent_at,omitzero"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
	LastError string    `json:"last_error,omitempty"`
}

func (j joinState) request() RequestState {
	return RequestState{CodeID: j.CodeID, Origin: j.Origin, Sent: j.RequestID != "", Status: j.RequestStatus,
		Reason: j.Reason, SentAt: j.SentAt, CheckedAt: j.CheckedAt, LastError: j.RequestError}
}

// LoadRequestState is a server's host code request; ok is false for a server set up from a
// pasted invite code (or not a regional server).
func LoadRequestState(st *store.Store, serverID string) (RequestState, bool, error) {
	j, err := loadJoin(st, serverID)
	if err != nil {
		return RequestState{}, false, err
	}
	if j.HostCode == "" || j.Origin == "" {
		return RequestState{}, false, nil
	}
	return j.request(), true, nil
}

// SendRequest sends the server's reply code to the creator's join service as a request (POST
// …/request with the host code), after the publish consent (Reply needs it), and keeps the
// request id for the status. Sending again (a changed name, an expired or declined request)
// replaces the earlier request on the creator's side.
func SendRequest(ctx context.Context, st *store.Store, serverID string) (RequestState, error) {
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return RequestState{}, err
	}
	if cfg.Role != store.RoleRegional || cfg.Creator == nil {
		return RequestState{}, fmt.Errorf("regional: %s is not a regional server", serverID)
	}
	j, err := loadJoin(st, serverID)
	if err != nil {
		return RequestState{}, err
	}
	if j.HostCode == "" || j.Origin == "" {
		return RequestState{}, ErrNotHostCodeServer
	}
	code, err := Reply(st, serverID)
	if err != nil {
		return RequestState{}, err
	}
	var out struct {
		RequestID string `json:"request_id"`
		Status    string `json:"status"`
	}
	err = joinCall(ctx, HTTPClient(), http.MethodPost, j.Origin, joinReqPath, j.HostCode, map[string]string{"reply": code}, http.StatusAccepted, &out)
	if err == nil && !requestIDRe.MatchString(out.RequestID) {
		err = errors.New("the creator's server gave an answer this app does not understand")
	}
	if err != nil {
		var je *joinError
		if errors.As(err, &je) && je.Status == http.StatusNotFound {
			err = errors.New("the creator's server does not take requests (it may be set up for invite codes only)")
		}
		return j.request(), err
	}
	now := time.Now().UTC().Truncate(time.Second)
	j, err = updateJoin(st, serverID, func(j *joinState) error {
		j.RequestID, j.RequestStatus, j.Reason, j.SentAt, j.CheckedAt, j.RequestError = out.RequestID, RequestPending, "", now, now, ""
		return nil
	})
	if err != nil {
		return RequestState{}, err
	}
	Log("request sent for %s (code %s)", serverID, j.CodeID)
	return j.request(), nil
}

// PollRequest asks the creator's join service for the request's status once and keeps it.
// Nothing is asked when no request was sent, when it was approved, declined or expired, or when
// the mirror already sees the server in the creator's list.
func PollRequest(ctx context.Context, st *store.Store, serverID string) (RequestState, error) {
	j, err := loadJoin(st, serverID)
	if err != nil {
		return RequestState{}, err
	}
	if j.RequestID == "" || j.Origin == "" || j.RequestStatus != RequestPending {
		return j.request(), nil
	}
	id := j.RequestID
	// save applies the answer unless the request was sent again meanwhile.
	save := func(f func(*joinState)) (RequestState, error) {
		nj, err := updateJoin(st, serverID, func(nj *joinState) error {
			if nj.RequestID == id {
				f(nj)
			}
			return nil
		})
		return nj.request(), err
	}
	if m, err := publicinfo.LoadMirrorState(st, serverID); err == nil && m.Listed {
		return save(func(nj *joinState) { nj.RequestStatus, nj.Reason, nj.RequestError = RequestApproved, "", "" })
	}
	if !requestIDRe.MatchString(id) {
		return j.request(), errors.New("regional: the saved request id is broken; send the request again")
	}
	var out struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	err = joinCall(ctx, HTTPClient(), http.MethodGet, j.Origin, joinStatusPath+id, "", nil, http.StatusOK, &out)
	now := time.Now().UTC().Truncate(time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return j.request(), ctx.Err()
		}
		var je *joinError
		if errors.As(err, &je) && je.Status == http.StatusNotFound {
			err = errors.New("the creator's server does not know this request (any more); send it again")
		}
		rs, serr := save(func(nj *joinState) { nj.CheckedAt, nj.RequestError = now, err.Error() })
		if serr != nil {
			return rs, serr
		}
		return rs, err
	}
	switch out.Status {
	case RequestPending, RequestApproved, RequestDeclined, RequestExpired:
	default:
		return j.request(), fmt.Errorf("the creator's server gave an unknown status %q", plainLine(out.Status, 20))
	}
	reason := ""
	if out.Status == RequestDeclined {
		reason = plainLine(out.Reason, 200)
	}
	rs, err := save(func(nj *joinState) {
		nj.RequestStatus, nj.Reason, nj.CheckedAt, nj.RequestError = out.Status, reason, now, ""
	})
	if err == nil && out.Status != RequestPending {
		Log("request for %s: %s", serverID, out.Status)
	}
	return rs, err
}

// requestEvery is RequestJob's period (a variable for tests).
var requestEvery = 10 * time.Minute

// RequestJob follows a host code server's request: PollRequest every 10 minutes while it is
// pending; onChange (may be nil) runs when its status changes. It idles (reading one small file
// per period) once the request is approved, declined or expired, or when the server was set
// up from an invite code; a request sent again is followed from the next period.
func RequestJob(st *store.Store, serverID string, onChange func()) Job {
	return &requestJob{st: st, id: serverID, onChange: onChange}
}

type requestJob struct {
	st       *store.Store
	id       string
	onChange func()
}

func (j *requestJob) Name() string { return "request:" + j.id }

func (j *requestJob) Run(ctx context.Context) error {
	t := time.NewTicker(requestEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		before, _, _ := LoadRequestState(j.st, j.id)
		rs, err := PollRequest(ctx, j.st, j.id)
		if err != nil && ctx.Err() == nil && !errors.Is(err, fs.ErrNotExist) {
			Log("request %s: %v", j.id, err)
		}
		if rs.Status != before.Status && j.onChange != nil {
			j.onChange()
		}
	}
}
