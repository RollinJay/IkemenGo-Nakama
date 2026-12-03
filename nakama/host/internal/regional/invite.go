// Package regional holds the volunteer's flows (spec §1.3, §2.4.3, §6.2 5): opening an invite
// code after the typed fingerprint check, setting up a server from it, the reply code, the
// mirror job that follows the creator's signed list (settings that only change data follow
// automatically; modules, Nakama version and game wait for the volunteer's OK), and the
// separate replace-creator flow.
package regional

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/download"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// Program-wide settings of the regional flows, set once by the program (and by tests).
var (
	// HTTPClient returns the client for every request to a host an invite or a list names
	// (list URLs, mirrors, modules bundles). It must be a safehttp client.
	HTTPClient = func() *http.Client { return safehttp.Client(store.TestMode()) }
	// ForkClient is the plain client for the fork's GitHub releases (forkrel.Official); nil
	// means forkrel's default. GitHub download URLs redirect, so it cannot be a safehttp client.
	ForkClient *http.Client
	// EmbeddedModules are the fork modules built into this app (ikemenmodules.FS, T2b): their
	// digest makes a bundle official, and the custom-modules review compares against them.
	EmbeddedModules fs.FS
	// Log receives the jobs' messages (no secrets, no URL queries).
	Log = func(format string, args ...any) {}
)

var (
	// ErrNotInvite means the code is not an invite code.
	ErrNotInvite = errors.New("regional: not an invite code")
	// ErrCustomModules means the invite's modules are not official and the volunteer has not
	// accepted the custom-modules review.
	ErrCustomModules = errors.New("regional: the game uses custom server modules; review and accept them first")
	// ErrDifferentCreator means a server on this machine already follows this list_id with
	// another root key; only ReplaceCreator may change that (§6.2 5).
	ErrDifferentCreator = errors.New("regional: a server here already follows this game with a different creator key; use replace-creator")
)

// InviteSummary is what the volunteer sees after pasting an invite (§1.3 step 1).
type InviteSummary struct {
	Invite      hostproto.Invite       `json:"invite"`
	Settings    hostproto.GameSettings `json:"settings"`
	Fingerprint string                 `json:"fingerprint"` // the creator's full fingerprint, confirmed by the typed prefix

	// List is the creator's signed list fetched from list_urls and verified against the
	// invite's keys; nil with ListWarning when no URL answered (continuing is allowed).
	List        *hostproto.ServerList `json:"list,omitempty"`
	ListURL     string                `json:"list_url,omitempty"`
	ListWarning string                `json:"list_warning,omitempty"`

	// Official is computed by this app: the bundle's digest is that of its embedded modules or
	// of a signed fork release (OfficialTag). The creator's word never sets it.
	Official    bool           `json:"official"`
	OfficialTag string         `json:"official_tag,omitempty"`
	Review      *ModulesReview `json:"review,omitempty"` // custom modules: what must be accepted
	// ModulesError: the bundle could not be fetched or did not match the settings.
	ModulesError string `json:"modules_error,omitempty"`

	// HostCode is set when the invite came with a host code from the game folder's directory
	// (no fingerprint was typed: the game's own keys vouch for it).
	HostCode *HostCodeInfo `json:"host_code,omitempty"`

	RankingProblems []string `json:"ranking_problems,omitempty"`
	RankingLines    []string `json:"ranking_lines,omitempty"`

	anchors  hostproto.TrustAnchors
	listBody []byte
	trust    hostproto.TrustState
	// inviteCode is the IKH1-INV code fetched with a host code.
	inviteCode string
}

// InviteCode is the invite code a host code fetched ("" for a pasted invite).
func (s InviteSummary) InviteCode() string { return s.inviteCode }

// officialModules asks forkrel.Official whether m is an official modules set for this app: the
// embedded modules, or a signed stable fork release no older than this app's own
// (forkrel.MinRelease). The creator's release hint and URL only say which release to check first.
func officialModules(ctx context.Context, m hostproto.ModulesRef) forkrel.Match {
	return forkrel.Official(ctx, ForkClient, m.Digest, embeddedDigest(), forkrel.MinRelease(publicinfo.AppVersion),
		m.Release, forkrel.TagFromURL(m.URL))
}

// embeddedDigest is the modules digest of EmbeddedModules, or "".
func embeddedDigest() string {
	if EmbeddedModules == nil {
		return ""
	}
	d, err := hostproto.ModulesDigest(EmbeddedModules)
	if err != nil {
		return ""
	}
	return d
}

// ParseInvite opens an invite code (§1.3 step 1). Before anything else, and before any network
// request, the typed fingerprint prefix (12 or more characters) must match the invite's first
// creator key; then the invite's signature (§3.1 signer rules), expiry and versions are
// checked. It then fetches the creator's list from list_urls through c (a safehttp client) and
// verifies it against the invite's keys, downloads the modules bundle and checks its sha256 and
// digest, decides whether the modules are official, and otherwise prepares the custom-modules
// review.
func ParseInvite(ctx context.Context, c *http.Client, code, fingerprintPrefix string) (InviteSummary, error) {
	tmp, err := os.MkdirTemp("", "ikemen-invite-")
	if err != nil {
		return InviteSummary{}, err
	}
	defer os.RemoveAll(tmp)
	return parseInvite(ctx, c, code, fingerprintPrefix, filepath.Join(tmp, "bundle.tar.gz"), time.Now())
}

// parseInvite is ParseInvite, keeping the downloaded bundle at bundlePath.
func parseInvite(ctx context.Context, c *http.Client, code, prefix, bundlePath string, now time.Time) (InviteSummary, error) {
	env, err := hostproto.DecodeCode(code)
	if err != nil {
		return InviteSummary{}, err
	}
	if env.Format != hostproto.KindInvite {
		return InviteSummary{}, ErrNotInvite
	}
	inv, anchors, err := hostproto.OpenInvite(env, prefix, now)
	if err != nil {
		return InviteSummary{}, err
	}
	return summarize(ctx, c, inv, anchors, hostproto.TrustState{}, bundlePath, now)
}

// summarize is the part of opening an invite that follows the trust check, shared by the typed
// fingerprint path (parseInvite) and the host code path (parseHostCode): the settings, the
// creator's list from list_urls verified against anchors (the invite's own keys, already
// trusted; trust is the state to start from: empty for a pasted invite, the state of the list
// that vouched for a host code's invite), the modules bundle, whether the modules are
// official, and the review.
func summarize(ctx context.Context, c *http.Client, inv hostproto.Invite, anchors hostproto.TrustAnchors, trust hostproto.TrustState, bundlePath string, now time.Time) (InviteSummary, error) {
	gs, err := inv.GameSettings()
	if err != nil {
		return InviteSummary{}, err
	}
	sum := InviteSummary{Invite: inv, Settings: gs, Fingerprint: hostproto.Fingerprint(anchors.Roots[0]), anchors: anchors}
	if c == nil {
		c = HTTPClient()
	}

	// The creator's list, from the invite's URLs.
	var problems []string
	for _, u := range inv.ListURLs {
		body, l, st, err := fetchList(ctx, c, u, anchors, trust, now)
		if err == nil && l.Game != gs.Game {
			err = fmt.Errorf("the list is for game %q", l.Game)
		}
		if err != nil {
			problems = append(problems, safehttp.StripQueries(u)+": "+err.Error())
			continue
		}
		sum.List, sum.ListURL, sum.listBody, sum.trust = &l, u, body, st
		break
	}
	if sum.List == nil {
		sum.ListWarning = "the creator's list could not be fetched or verified (" + strings.Join(problems, "; ") + "); you may continue"
	}
	if err := ctx.Err(); err != nil {
		return sum, err
	}

	// The modules bundle.
	if err := fetchBundle(ctx, c, gs.Modules, bundlePath); err != nil {
		sum.ModulesError = err.Error()
	} else {
		dir := bundlePath + ".d"
		defer os.RemoveAll(dir)
		if err := publicinfo.ExtractBundle(bundlePath, gs.Modules.SHA256, gs.Modules.Digest, dir); err != nil {
			sum.ModulesError = err.Error()
		} else {
			if problems, lines, err := rankcheck.Check(dir, map[string]string{"IKEMEN_RANKING": rankcheck.EnvFromJSON(gs.Ranking)}); err == nil {
				sum.RankingProblems, sum.RankingLines = problems, lines
			}
			m := officialModules(ctx, gs.Modules)
			sum.Official = m.OK
			if m.OK {
				sum.OfficialTag = m.Tag
			} else {
				rev, err := ScanModules(dir, EmbeddedModules)
				if err != nil {
					return sum, err
				}
				rev.Note = m.Refused
				sum.Review = &rev
			}
		}
	}
	return sum, nil
}

// fetchBundle downloads a modules bundle through c (its URL must pass safehttp's rules) and
// checks its sha256.
func fetchBundle(ctx context.Context, c *http.Client, m hostproto.ModulesRef, dest string) error {
	if _, err := safehttp.CheckURL(m.URL); err != nil {
		return err
	}
	if err := download.CheckFile(dest, m.SHA256); err == nil {
		return nil // already here
	}
	return download.File(ctx, c, m.URL, m.SHA256, dest, nil)
}

// fetchList GETs one list URL through c and verifies it with VerifyList. It returns the body
// exactly as served (the mirror keeps it unchanged).
func fetchList(ctx context.Context, c *http.Client, u string, a hostproto.TrustAnchors, st hostproto.TrustState, now time.Time) ([]byte, hostproto.ServerList, hostproto.TrustState, error) {
	body, env, err := getEnvelope(ctx, c, u)
	if err != nil {
		return nil, hostproto.ServerList{}, st, err
	}
	l, nst, err := hostproto.VerifyList(env, a, st, now)
	if err != nil {
		return nil, l, st, err
	}
	return body, l, nst, nil
}

func getEnvelope(ctx context.Context, c *http.Client, u string) ([]byte, hostproto.Envelope, error) {
	if _, err := safehttp.CheckURL(u); err != nil {
		return nil, hostproto.Envelope{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, hostproto.Envelope{}, safehttp.RedactURL(err)
	}
	req.Header.Set("User-Agent", "ikemen-host/"+publicinfo.AppVersion)
	resp, err := c.Do(req)
	if err != nil {
		return nil, hostproto.Envelope{}, safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, hostproto.Envelope{}, fmt.Errorf("answered %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, hostproto.MaxEnvelopeBytes+1))
	if err != nil {
		return nil, hostproto.Envelope{}, safehttp.RedactURL(err)
	}
	env, err := hostproto.UnmarshalEnvelope(body)
	if err != nil {
		return nil, env, err
	}
	return body, env, nil
}
