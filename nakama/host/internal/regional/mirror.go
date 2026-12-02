package regional

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Restarter restarts a server (the supervisor) after its settings changed.
type Restarter interface {
	RestartServer(ctx context.Context, id string) error
}

// AutoFields are the settings that follow the creator automatically (§2.4.3): data only.
// Every other change (modules, nakama_version, game, v) waits for the volunteer's OK, and so
// does a ranked_env change that keeps replays longer or larger (raisesRetention).
var AutoFields = []string{"ranking", "ranked_rules", "ranked_env", "build", "title", "creator_name", "stun_servers", "relay_recommended"}

// SettingsChanges lists the top-level settings fields (JSON names) that differ between two
// raw settings values.
func SettingsChanges(oldRaw, newRaw []byte) ([]string, error) {
	var a, b map[string]json.RawMessage
	if err := json.Unmarshal(oldRaw, &a); err != nil {
		return nil, fmt.Errorf("regional: settings: %w", err)
	}
	if err := json.Unmarshal(newRaw, &b); err != nil {
		return nil, fmt.Errorf("regional: settings: %w", err)
	}
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		if !jsonEqual(a[k], b[k]) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

// jsonEqual compares two JSON values by meaning (null and absent are equal).
func jsonEqual(x, y json.RawMessage) bool {
	norm := func(r json.RawMessage) any {
		t := bytes.TrimSpace(r)
		if len(t) == 0 || string(t) == "null" {
			return nil
		}
		var v any
		if json.Unmarshal(t, &v) != nil {
			return string(t)
		}
		return v
	}
	return reflect.DeepEqual(norm(x), norm(y))
}

// onlyAuto tells whether every changed field may follow automatically.
// retentionKeys are the ranked_env values that decide how much of players' data a server
// keeps and for how long.
var retentionKeys = []string{"IKEMEN_RANKED_REPLAY_DAYS", "IKEMEN_RANKED_REPLAY_MAX_BYTES"}

// raisesRetention reports whether newRaw keeps replays longer or larger than oldRaw. Such a
// ranked_env change waits for the volunteer's OK: it is their disk and their players' data.
// Unreadable settings count as raising it.
func raisesRetention(oldRaw, newRaw []byte) bool {
	a, err := hostproto.ParseSettings(oldRaw)
	if err != nil {
		return true
	}
	b, err := hostproto.ParseSettings(newRaw)
	if err != nil {
		return true
	}
	for _, k := range retentionKeys {
		if b.RankedEnvValue(k) > a.RankedEnvValue(k) {
			return true
		}
	}
	return false
}

func onlyAuto(changed []string) bool {
	for _, f := range changed {
		if !slices.Contains(AutoFields, f) {
			return false
		}
	}
	return true
}

func pendingPath(st *store.Store, id string) string {
	return st.Path("servers", id, "settings.pending.json")
}

// setPending stores newRaw as the settings waiting for the volunteer's OK, unless they equal
// the current ones (then any pending settings are dropped). It changes cfg; the caller saves.
func setPending(st *store.Store, cfg *store.ServerConfig, newRaw []byte) error {
	raw, _, err := st.Settings(cfg.ID)
	if err != nil {
		return err
	}
	if hostproto.SettingsDigest(raw) == hostproto.SettingsDigest(newRaw) {
		cfg.PendingSettings = ""
		if err := os.Remove(pendingPath(st, cfg.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if _, err := hostproto.ParseSettings(newRaw); err != nil {
		return err
	}
	if err := publicinfo.WriteFileAtomic(pendingPath(st, cfg.ID), newRaw); err != nil {
		return err
	}
	cfg.PendingSettings = hostproto.SettingsDigest(newRaw)
	return nil
}

// MirrorResult is what one mirror pass did.
type MirrorResult struct {
	Accepted    bool     `json:"accepted"` // a list verified
	Seq         int64    `json:"seq"`
	Wrote       bool     `json:"wrote"`        // public/<id>/servers.json was updated
	Changed     []string `json:"changed"`      // settings fields that differ from the local ones
	AutoApplied bool     `json:"auto_applied"` // the settings were saved and the server restarted
	Pending     bool     `json:"pending"`      // the settings wait for the volunteer's OK
	Listed      bool     `json:"listed"`       // an active entry has this host key and server id
	Paused      bool     `json:"paused"`
}

// MirrorOnce is one pass of MirrorJob (§2.4.3): it fetches the creator's list from the link's
// URLs and the mirrors the last list named, verifies each with VerifyList (in seq order, from
// servers/<id>/creator-trust.json) and keeps the highest; it mirrors that list unchanged into
// public/<id>/servers.json, records creator_seen_at, follows the settings (data-only changes
// are saved and the server restarted when auto-apply is on; anything else becomes
// PendingSettings) and detects the approval by (host key, server id).
func MirrorOnce(ctx context.Context, st *store.Store, serverID string, sv Restarter) (MirrorResult, error) {
	var res MirrorResult
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return res, err
	}
	if cfg.Role != store.RoleRegional {
		return res, fmt.Errorf("regional: %s is not a regional server", serverID)
	}
	anchors, err := anchorsOf(cfg.Creator)
	if err != nil {
		return res, err
	}
	trust, err := LoadTrust(st, serverID)
	if err != nil {
		return res, err
	}
	m, err := publicinfo.LoadMirrorState(st, serverID)
	if err != nil {
		return res, err
	}
	now := timeNow()
	m.LastTry = now.UTC().Truncate(time.Second)

	// Candidate URLs: the creator's, then the mirrors the current list names (not our own).
	urls := slices.Clone(cfg.Creator.ListURLs)
	own := strings.ToLower(publicinfo.WellKnownURL(cfg.PublicHost, cfg.PublicPort, "servers.json"))
	if b, err := os.ReadFile(filepath.Join(publicinfo.PublicDir(st, serverID), "servers.json")); err == nil {
		if env, err := hostproto.UnmarshalEnvelope(b); err == nil {
			if p, err := env.PayloadBytes(); err == nil {
				var l struct {
					Mirrors []string `json:"mirrors"`
				}
				if json.Unmarshal(p, &l) == nil {
					for _, u := range l.Mirrors {
						if strings.ToLower(u) != own && !slices.Contains(urls, u) && len(urls) < 1+hostproto.MaxMirrors {
							urls = append(urls, u)
						}
					}
				}
			}
		}
	}

	type got struct {
		url  string
		body []byte
		env  hostproto.Envelope
		seq  int64
	}
	c := HTTPClient()
	var cands []got
	var problems []string
	for _, u := range urls {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		body, env, err := getEnvelope(ctx, c, u)
		if err != nil {
			problems = append(problems, safehttp.StripQueries(u)+": "+err.Error())
			continue
		}
		var head struct {
			Seq int64 `json:"seq"`
		}
		if p, err := env.PayloadBytes(); err == nil {
			_ = json.Unmarshal(p, &head)
		}
		cands = append(cands, got{u, body, env, head.Seq})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].seq < cands[j].seq })
	var best *got
	var bestList hostproto.ServerList
	for i := range cands {
		l, nst, err := hostproto.VerifyList(cands[i].env, anchors, trust, now)
		if err != nil {
			problems = append(problems, safehttp.StripQueries(cands[i].url)+": "+err.Error())
			continue
		}
		trust, best, bestList = nst, &cands[i], l
	}
	if best == nil {
		m.LastError = "no list verified: " + strings.Join(problems, "; ")
		if err := publicinfo.SaveMirrorState(st, serverID, m); err != nil {
			return res, err
		}
		return res, errors.New("regional: " + m.LastError)
	}
	res.Accepted, res.Seq = true, bestList.Seq
	if err := saveTrust(st, serverID, trust); err != nil {
		return res, err
	}
	if bestList.Seq != m.ListSeq || !fileExists(filepath.Join(publicinfo.PublicDir(st, serverID), "servers.json")) {
		if err := publicinfo.WriteFileAtomic(filepath.Join(publicinfo.PublicDir(st, serverID), "servers.json"), best.body); err != nil {
			return res, err
		}
		res.Wrote = true
	}
	m.CreatorSeenAt, m.ListSeq, m.Source, m.LastError = now.UTC().Truncate(time.Second), bestList.Seq, safehttp.StripQueries(best.url), ""

	// Approval: an entry with our host key and our server id.
	key, err := st.HostKey()
	if err != nil {
		return res, err
	}
	ours := hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey))
	m.Listed, m.Paused = false, false
	for _, e := range bestList.Servers {
		if e.HostKey == ours && e.ID == serverID {
			m.Listed = e.Status == hostproto.StatusActive
			m.Paused = e.Status == hostproto.StatusPaused
		}
	}
	if m.Listed && m.ListedSince.IsZero() {
		m.ListedSince = m.CreatorSeenAt
	}
	if !m.Listed && !m.Paused {
		m.ListedSince = time.Time{}
	}
	res.Listed, res.Paused = m.Listed, m.Paused
	if err := publicinfo.SaveMirrorState(st, serverID, m); err != nil {
		return res, err
	}

	// Settings follow.
	raw, _, err := st.Settings(serverID)
	if err != nil {
		return res, err
	}
	newRaw := []byte(bestList.Settings)
	if hostproto.SettingsDigest(raw) == bestList.SettingsDigest {
		if cfg.PendingSettings != "" {
			if err := setPending(st, &cfg, newRaw); err != nil {
				return res, err
			}
			if err := st.SaveServer(cfg); err != nil {
				return res, err
			}
		}
		return res, nil
	}
	if res.Changed, err = SettingsChanges(raw, newRaw); err != nil {
		return res, err
	}
	if cfg.AutoApplySettings && onlyAuto(res.Changed) && !raisesRetention(raw, newRaw) {
		if err := st.SaveSettings(serverID, newRaw); err != nil {
			return res, err
		}
		cfg.PendingSettings = ""
		_ = os.Remove(pendingPath(st, serverID))
		if err := st.SaveServer(cfg); err != nil {
			return res, err
		}
		res.AutoApplied = true
		Log("server %s: settings from %s applied (%s)", serverID, cfg.Creator.CreatorName, strings.Join(res.Changed, ", "))
		// A server the volunteer stopped stays stopped: the new settings apply at its next start.
		if sv != nil && cfg.Enabled {
			if err := sv.RestartServer(ctx, serverID); err != nil {
				return res, fmt.Errorf("regional: restart after the settings change: %w", err)
			}
		}
		return res, nil
	}
	if cfg.PendingSettings != bestList.SettingsDigest {
		if err := setPending(st, &cfg, newRaw); err != nil {
			return res, err
		}
		if err := st.SaveServer(cfg); err != nil {
			return res, err
		}
		Log("server %s: an update from %s needs your OK (%s)", serverID, cfg.Creator.CreatorName, strings.Join(res.Changed, ", "))
	}
	res.Pending = true
	return res, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// mirrorEvery is MirrorJob's period (a variable for tests).
var mirrorEvery = 15 * time.Minute

// MirrorJob returns the job that runs MirrorOnce every 15 minutes (§2.4.3).
func MirrorJob(st *store.Store, serverID string, sv Restarter) Job {
	return &mirrorJob{st: st, id: serverID, sv: sv}
}

type mirrorJob struct {
	st *store.Store
	id string
	sv Restarter
}

func (j *mirrorJob) Name() string { return "mirror:" + j.id }

func (j *mirrorJob) Run(ctx context.Context) error {
	t := time.NewTicker(mirrorEvery)
	defer t.Stop()
	for {
		if _, err := MirrorOnce(ctx, j.st, j.id, j.sv); err != nil && ctx.Err() == nil {
			Log("mirror %s: %v", j.id, err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// PendingInfo describes settings waiting for the volunteer's OK (the dashboard's "Update from
// <creator> needs your OK").
type PendingInfo struct {
	Digest      string                 `json:"digest"`
	Changed     []string               `json:"changed"`
	Settings    hostproto.GameSettings `json:"settings"`
	Official    bool                   `json:"official"`
	OfficialTag string                 `json:"official_tag,omitempty"`
	Review      *ModulesReview         `json:"review,omitempty"` // when the new modules are custom
}

// ReviewPending returns the pending settings with the changed fields and, when the modules
// change, the official label (computed here) or the custom-modules review. The bundle is
// downloaded and verified on the way. fs.ErrNotExist when nothing is pending.
func ReviewPending(ctx context.Context, st *store.Store, serverID string) (PendingInfo, error) {
	cfg, newRaw, gs, err := loadPending(st, serverID)
	if err != nil {
		return PendingInfo{}, err
	}
	raw, old, err := st.Settings(serverID)
	if err != nil {
		return PendingInfo{}, err
	}
	changed, err := SettingsChanges(raw, newRaw)
	if err != nil {
		return PendingInfo{}, err
	}
	info := PendingInfo{Digest: cfg.PendingSettings, Changed: changed, Settings: gs, Official: true}
	if modulesChanged(old.Modules, gs.Modules) {
		info.OfficialTag, info.Official, info.Review, err = checkModules(ctx, st, gs.Modules)
		if err != nil {
			return info, err
		}
	}
	return info, nil
}

// modulesChanged tells whether the pending settings bring another modules bundle.
func modulesChanged(a, b hostproto.ModulesRef) bool {
	return a.Digest != b.Digest || a.SHA256 != b.SHA256
}

// checkModules downloads and verifies a modules bundle and tells whether it is an official
// fork release; when it is not, it returns the custom-modules review.
func checkModules(ctx context.Context, st *store.Store, m hostproto.ModulesRef) (tag string, official bool, review *ModulesReview, err error) {
	dir, cleanup, err := fetchAndExtract(ctx, st, m)
	if err != nil {
		return "", false, nil, err
	}
	defer cleanup()
	tag, official = forkrel.Official(ctx, ForkClient, m.Digest, embeddedDigest(), m.Release, forkrel.TagFromURL(m.URL))
	if official {
		return tag, true, nil, nil
	}
	rev, err := ScanModules(dir, EmbeddedModules)
	if err != nil {
		return "", false, nil, err
	}
	return "", false, &rev, nil
}

// ErrPendingChanged means the update waiting for the volunteer's OK is not the one they
// looked at (the creator published again meanwhile, or nothing waits any more).
var ErrPendingChanged = errors.New("regional: the creator's update changed since you looked at it; look at it again before you apply it")

func loadPending(st *store.Store, id string) (store.ServerConfig, []byte, hostproto.GameSettings, error) {
	cfg, err := st.LoadServer(id)
	if err != nil {
		return cfg, nil, hostproto.GameSettings{}, err
	}
	if cfg.PendingSettings == "" {
		return cfg, nil, hostproto.GameSettings{}, fmt.Errorf("regional: no settings are waiting: %w", fs.ErrNotExist)
	}
	newRaw, err := os.ReadFile(pendingPath(st, id))
	if err != nil {
		return cfg, nil, hostproto.GameSettings{}, fmt.Errorf("regional: %w", err)
	}
	if hostproto.SettingsDigest(newRaw) != cfg.PendingSettings {
		return cfg, nil, hostproto.GameSettings{}, errors.New("regional: the pending settings file does not match its digest")
	}
	gs, err := hostproto.ParseSettings(newRaw)
	return cfg, newRaw, gs, err
}

// fetchAndExtract downloads a bundle to its content-addressed place (if not there yet),
// checks it and unpacks it into a temporary folder for review.
func fetchAndExtract(ctx context.Context, st *store.Store, m hostproto.ModulesRef) (dir string, cleanup func(), err error) {
	bundle := publicinfo.BundlePath(st, m.SHA256)
	if err := os.MkdirAll(filepath.Dir(bundle), 0o700); err != nil {
		return "", nil, err
	}
	if err := fetchBundle(ctx, HTTPClient(), m, bundle); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp("", "ikemen-modules-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { os.RemoveAll(tmp) }
	dir = filepath.Join(tmp, "modules")
	if err := publicinfo.ExtractBundle(bundle, m.SHA256, m.Digest, dir); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

// ApplyPending applies the settings waiting for the volunteer's OK (§2.4.3): a new modules
// bundle is downloaded and verified (sha256 and digest) and becomes the server's modules
// source; a new Nakama version must be installed first; then the settings are saved verbatim
// and the server restarted (only when it is enabled: a stopped server stays stopped).
//
// digest is the pending digest the volunteer reviewed (PendingInfo.Digest): anything else
// waiting is refused with ErrPendingChanged. Modules that are not an official fork release
// need acceptCustomModules (ErrCustomModules otherwise), checked again here.
func ApplyPending(ctx context.Context, st *store.Store, serverID, digest string, acceptCustomModules bool, sv Restarter) error {
	cfg, newRaw, gs, err := loadPending(st, serverID)
	if errors.Is(err, fs.ErrNotExist) && digest != "" {
		return ErrPendingChanged
	}
	if err != nil {
		return err
	}
	if digest == "" || digest != cfg.PendingSettings {
		return ErrPendingChanged
	}
	_, old, err := st.Settings(serverID)
	if err != nil {
		return err
	}
	if gs.NakamaVersion != old.NakamaVersion {
		hc, err := st.LoadHost()
		if err != nil {
			return err
		}
		if v := hc.Programs["nakama"].Version; v != "" && v != gs.NakamaVersion {
			return fmt.Errorf("regional: install Nakama %s first (this computer has %s)", gs.NakamaVersion, v)
		}
	}
	if modulesChanged(old.Modules, gs.Modules) {
		_, official, _, err := checkModules(ctx, st, gs.Modules)
		if err != nil {
			return err
		}
		if !official && !acceptCustomModules {
			return ErrCustomModules
		}
		cfg.ModulesSource = "bundle:" + gs.Modules.SHA256
	}
	if err := st.SaveSettings(serverID, newRaw); err != nil {
		return err
	}
	cfg.PendingSettings = ""
	if err := st.SaveServer(cfg); err != nil {
		return err
	}
	_ = os.Remove(pendingPath(st, serverID))
	if sv != nil && cfg.Enabled {
		return sv.RestartServer(ctx, serverID)
	}
	return nil
}

// timeNow is the mirror's clock (a variable so tests can replay dated scenarios).
var timeNow = time.Now
