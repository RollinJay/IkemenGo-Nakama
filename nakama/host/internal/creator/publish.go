package creator

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// List timing (§2.4.3).
const (
	ListLifetime   = 30 * 24 * time.Hour  // expires_at = issued_at + 30 days
	RepublishAfter = 7 * 24 * time.Hour   // the publisher re-signs an unchanged list after 7 days
	RenewBefore    = 30 * 24 * time.Hour  // the dashboard asks for a renewal this long before expiry
	MaxDelegation  = 120 * 24 * time.Hour // a delegation's longest life
)

var (
	// ErrNoDelegation means there is no publishing key with a delegation (run SetupKeys).
	ErrNoDelegation = errors.New("creator: no publishing key and delegation; set up the keys first")
	// ErrDelegationExpired means the delegation has expired: clients would refuse the list, so
	// nothing is published until it is renewed (Delegate).
	ErrDelegationExpired = errors.New("creator: the publishing delegation has expired; renew it with the root key")
	// ErrNoDefaultServer means the list has no default server yet (SetDefaultServer).
	ErrNoDefaultServer = errors.New("creator: no default server for the list yet")
)

// pubMu serializes publishing and the key operations: two lists published in the same second
// must never get the same seq with different payloads (clients refuse an equal seq with
// another payload), and the publisher job must never slip an ordinary list in between the
// steps of a key change. Exported functions that publish take it; publish expects it held.
var pubMu sync.Mutex

// listSigning says how a list is signed: by the publishing key with its delegation (the usual
// case), or directly by unlocked root and recovery keys (key changes, §3.1).
type listSigning struct {
	direct  []*store.Unlocked
	keys    hostproto.ListKeys
	anchors *hostproto.TrustAnchors // for the self-check; nil: the creator's current keys
}

// buildList makes the unsigned list from the state at now (seq and times not yet set) and the
// default server's raw settings.
func buildList(st *store.Store, ls ListState) (hostproto.ServerList, error) {
	if ls.DefaultServer == "" {
		return hostproto.ServerList{}, ErrNoDefaultServer
	}
	raw, gs, err := st.Settings(ls.DefaultServer)
	if err != nil {
		return hostproto.ServerList{}, err
	}
	servers, err := st.Servers()
	if err != nil {
		return hostproto.ServerList{}, err
	}
	hostKey, err := st.HostKey()
	if err != nil {
		return hostproto.ServerList{}, err
	}
	hostPub := hostproto.FormatPublicKey(hostKey.Public().(ed25519.PublicKey))
	var own []hostproto.ServerEntry
	for _, cfg := range servers {
		if !isCreatorRole(cfg.Role) {
			continue
		}
		added := ls.OwnAdded[cfg.ID]
		if added.IsZero() {
			added = time.Unix(0, 0).UTC() // filled in by publish
		}
		own = append(own, hostproto.ServerEntry{
			ID:          cfg.ID,
			Name:        firstNonEmpty(cfg.Title, gs.Title),
			Region:      cfg.Region,
			RegionLabel: firstNonEmpty(cfg.RegionLabel, cfg.Region),
			Host:        cfg.PublicHost,
			Port:        cfg.PublicPort,
			SSL:         true,
			ServerKey:   cfg.ServerKey,
			Operator:    gs.CreatorName,
			HostKey:     hostPub,
			AddedAt:     added,
			Status:      hostproto.StatusActive,
		})
	}
	sort.SliceStable(own, func(i, j int) bool {
		return own[i].ID == ls.DefaultServer || (own[j].ID != ls.DefaultServer && own[i].ID < own[j].ID)
	})
	var mirrors []string
	for _, e := range ls.Entries {
		if e.Status == hostproto.StatusActive && len(mirrors) < hostproto.MaxMirrors {
			mirrors = append(mirrors, publicinfo.WellKnownURL(e.Host, e.Port, "servers.json"))
		}
	}
	if mirrors == nil {
		mirrors = []string{}
	}
	return hostproto.ServerList{
		V:              1,
		ListID:         ls.ListID,
		Game:           gs.Game,
		Title:          gs.Title,
		Settings:       json.RawMessage(raw),
		SettingsDigest: hostproto.SettingsDigest(raw),
		DefaultServer:  ls.DefaultServer,
		Mirrors:        mirrors,
		Servers:        append(own, ls.Entries...),
	}, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// contentHash identifies what a list says, without its seq and times, plus the delegation it
// would carry: the publisher re-signs when it changes.
func contentHash(l hostproto.ServerList, deleg *hostproto.Envelope) string {
	l.Seq, l.IssuedAt, l.ExpiresAt = 0, time.Time{}, time.Time{}
	for i := range l.Servers {
		if l.Servers[i].AddedAt.Unix() == 0 {
			l.Servers[i].AddedAt = time.Time{}
		}
	}
	b, _ := json.Marshal(l)
	h := sha256.New()
	h.Write(b)
	if deleg != nil {
		h.Write(hostproto.MarshalEnvelope(*deleg))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// creatorAnchors are the trust anchors of the creator's current keys.
func creatorAnchors(st *store.Store, listID string) (hostproto.TrustAnchors, error) {
	roots, recovery, err := st.CreatorPublic()
	if err != nil {
		return hostproto.TrustAnchors{}, err
	}
	if len(roots) == 0 && len(recovery) == 0 {
		return hostproto.TrustAnchors{}, errors.New("creator: no creator keys yet; set up the keys first")
	}
	return hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: listID}, nil
}

// currentDelegation returns the publishing key and its delegation, checked against the
// creator's keys and valid at now (no grace).
func currentDelegation(st *store.Store, listID string, now time.Time) (ed25519.PrivateKey, *hostproto.Envelope, hostproto.Delegation, error) {
	priv, env, err := st.PublishingKey()
	if errors.Is(err, store.ErrNoPublishingKey) {
		return nil, nil, hostproto.Delegation{}, ErrNoDelegation
	}
	if err != nil {
		return nil, nil, hostproto.Delegation{}, err
	}
	a, err := creatorAnchors(st, listID)
	if err != nil {
		return nil, nil, hostproto.Delegation{}, err
	}
	d, err := hostproto.OpenDelegation(*env, append(slices.Clone(a.Roots), a.Recovery...), listID, now)
	if err != nil {
		var raw hostproto.Delegation
		if p, perr := env.PayloadBytes(); perr == nil && json.Unmarshal(p, &raw) == nil && !raw.ExpiresAt.IsZero() && !now.Before(raw.ExpiresAt) {
			return nil, nil, raw, fmt.Errorf("%w (%v)", ErrDelegationExpired, err)
		}
		return nil, nil, hostproto.Delegation{}, fmt.Errorf("creator: %w", err)
	}
	if !now.Before(d.ExpiresAt) {
		return nil, nil, d, ErrDelegationExpired
	}
	if !d.Allows(hostproto.ScopeList) {
		return nil, nil, d, errors.New("creator: the delegation does not allow signing lists")
	}
	return priv, env, d, nil
}

// Publish signs the current list with the publishing key and its delegation and publishes it
// (§2.4.3): creator/published/<seq>.json, public/<id>/servers.json for each creator server, and
// for a list-only creator servers.json, info.json and the modules bundle in its export folder.
// seq = max(previous + 1, unix now); expires_at = issued_at + 30 days. It refuses while the
// delegation is expired, and refuses a list holding a known secret.
func Publish(st *store.Store) (hostproto.ServerList, error) {
	pubMu.Lock()
	defer pubMu.Unlock()
	return publish(st, listSigning{}, time.Now())
}

func publish(st *store.Store, sg listSigning, now time.Time) (hostproto.ServerList, error) {
	now = now.UTC().Truncate(time.Second)
	mu.Lock()
	ls, err := loadList(st)
	mu.Unlock()
	if err != nil {
		return hostproto.ServerList{}, err
	}
	l, err := buildList(st, ls)
	if err != nil {
		return l, err
	}
	l.Seq = max(ls.Seq+1, now.Unix())
	l.IssuedAt = now
	l.ExpiresAt = now.Add(ListLifetime)
	l.Keys = sg.keys
	if ls.OwnAdded == nil {
		ls.OwnAdded = map[string]time.Time{}
	}
	for i := range l.Servers {
		if l.Servers[i].AddedAt.Unix() == 0 {
			l.Servers[i].AddedAt = now
			ls.OwnAdded[l.Servers[i].ID] = now
		}
	}
	if err := l.Validate(); err != nil {
		return l, fmt.Errorf("creator: %w", err)
	}
	payload, err := json.Marshal(l)
	if err != nil {
		return l, err
	}
	secrets, err := publicinfo.KnownSecrets(st)
	if err != nil {
		return l, err
	}
	if err := hostproto.RejectSecrets(payload, secrets); err != nil {
		return l, fmt.Errorf("creator: list: %w", err)
	}

	var env hostproto.Envelope
	var deleg *hostproto.Envelope
	if len(sg.direct) == 0 {
		if len(l.Keys.Next) > 0 || len(l.Keys.Revoked) > 0 {
			return l, errors.New("creator: key changes need a list signed by a root or recovery key")
		}
		priv, de, _, err := currentDelegation(st, ls.ListID, now)
		if err != nil {
			return l, err
		}
		if env, err = hostproto.Sign(hostproto.KindServerList, payload, priv); err != nil {
			return l, err
		}
		env.Delegation, deleg = de, de
	} else {
		if env, err = sg.direct[0].Sign(hostproto.KindServerList, payload); err != nil {
			return l, err
		}
		for _, u := range sg.direct[1:] {
			if env, err = u.Cosign(env); err != nil {
				return l, err
			}
		}
	}

	// Self-check: a client with the anchors (and no state) must accept this list.
	a := sg.anchors
	if a == nil {
		ca, err := creatorAnchors(st, ls.ListID)
		if err != nil {
			return l, err
		}
		a = &ca
	}
	if _, _, err := hostproto.VerifyList(env, *a, hostproto.TrustState{}, now); err != nil {
		return l, fmt.Errorf("creator: the signed list would be refused: %w", err)
	}

	data := hostproto.MarshalEnvelope(env)
	if err := publicinfo.WriteFileAtomic(publishedPath(st, l.Seq), data); err != nil {
		return l, err
	}
	servers, err := st.Servers()
	if err != nil {
		return l, err
	}
	for _, cfg := range servers {
		if !isCreatorRole(cfg.Role) {
			continue
		}
		if err := publicinfo.WriteFileAtomic(filepath.Join(publicinfo.PublicDir(st, cfg.ID), "servers.json"), data); err != nil {
			return l, err
		}
		if cfg.Role == store.RoleCreatorExternal && cfg.ExportDir != "" {
			if err := publicinfo.WriteFileAtomic(filepath.Join(cfg.ExportDir, "servers.json"), data); err != nil {
				return l, err
			}
		}
	}

	mu.Lock()
	cur, err := loadList(st)
	if err == nil {
		cur.Seq = l.Seq
		cur.PublishedAt = now
		cur.PublishedHash, cur.PublishedKeyChange = contentHash(l, deleg), false
		if len(sg.direct) > 0 {
			// A key-change list stays the served list until the list itself changes or is
			// RepublishAfter old: players who fetch only now and then must still see the
			// revocation (or the new root), which an ordinary list cannot carry. Its hash is
			// that of the same list without keys, compared without the delegation.
			held := l
			held.Keys = hostproto.ListKeys{}
			cur.PublishedHash, cur.PublishedKeyChange = contentHash(held, nil), true
		}
		if cur.OwnAdded == nil {
			cur.OwnAdded = map[string]time.Time{}
		}
		for id, t := range ls.OwnAdded {
			if _, ok := cur.OwnAdded[id]; !ok {
				cur.OwnAdded[id] = t
			}
		}
		for _, k := range l.Keys.Revoked {
			if !slices.Contains(cur.RevokedKeys, k) {
				cur.RevokedKeys = append(cur.RevokedKeys, k)
			}
		}
		cur.LastError, cur.LastErrorAt = "", time.Time{}
		err = saveList(st, cur)
	}
	mu.Unlock()
	if err != nil {
		return l, err
	}

	// info.json follows the new seq; for a list-only creator it is part of the export.
	for _, cfg := range servers {
		if !isCreatorRole(cfg.Role) {
			continue
		}
		if _, err := publicinfo.WriteInfo(st, cfg.ID); err != nil {
			if cfg.Role == store.RoleCreatorExternal {
				return l, err
			}
			Log("info %s: %v", cfg.ID, err)
		}
	}
	return l, nil
}

// NeedsPublish tells whether the list differs from the last one published, or the last publish
// is RepublishAfter old. After a key-change list (signed directly by a root or recovery key)
// a new delegation alone is not a change: that list keeps being served (see publish).
func NeedsPublish(st *store.Store, now time.Time) (bool, error) {
	mu.Lock()
	ls, err := loadList(st)
	mu.Unlock()
	if err != nil {
		return false, err
	}
	l, err := buildList(st, ls)
	if err != nil {
		return false, err
	}
	_, deleg, err := st.PublishingKey()
	if err != nil && !errors.Is(err, store.ErrNoPublishingKey) {
		return false, err
	}
	if ls.PublishedKeyChange {
		deleg = nil
	}
	if ls.Seq == 0 || contentHash(l, deleg) != ls.PublishedHash {
		return true, nil
	}
	return now.Sub(ls.PublishedAt) >= RepublishAfter, nil
}

// publisherEvery is how often PublisherJob looks for changes (a variable for tests).
var publisherEvery = time.Minute

// PublisherJob returns the job that re-signs and publishes the list when it changed (settings,
// hosts, the delegation) or when the last publish is 7 days old (§2.4.3). With an expired
// delegation it publishes nothing and records the error for the dashboard.
func PublisherJob(st *store.Store) Job { return &publisherJob{st: st} }

type publisherJob struct{ st *store.Store }

func (j *publisherJob) Name() string { return "publisher" }

func (j *publisherJob) Run(ctx context.Context) error {
	t := time.NewTicker(publisherEvery)
	defer t.Stop()
	for {
		j.tick(time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (j *publisherJob) tick(now time.Time) {
	// The check and the publish happen under one lock, so a key operation running meanwhile
	// is never overwritten by a list decided on before it.
	pubMu.Lock()
	defer pubMu.Unlock()
	need, err := NeedsPublish(j.st, now)
	if errors.Is(err, ErrNoDefaultServer) {
		return
	}
	if err == nil && !need {
		return
	}
	if err == nil {
		_, err = publish(j.st, listSigning{}, time.Now())
	}
	if err != nil {
		Log("publish: %v", err)
		mu.Lock()
		if ls, lerr := loadList(j.st); lerr == nil {
			ls.LastError, ls.LastErrorAt = err.Error(), now.UTC()
			_ = saveList(j.st, ls)
		}
		mu.Unlock()
	}
}

// Directory is the servers.json directory (§3.6) for the creator's game: the list id, where
// the list is served, the root and recovery public keys, min_seq and the latest published list
// as the snapshot. It needs a published list.
func Directory(st *store.Store) (hostproto.Directory, error) {
	env, seq, err := LatestPublished(st)
	if err != nil {
		return hostproto.Directory{}, err
	}
	ls, err := LoadListState(st)
	if err != nil {
		return hostproto.Directory{}, err
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return hostproto.Directory{}, err
	}
	d := hostproto.Directory{V: 1, ListID: ls.ListID, URLs: ls.ListURLs, Keys: ck.Roots,
		RecoveryKeys: ck.Recovery, MinSeq: seq, Snapshot: &env}
	if err := d.Validate(); err != nil {
		return d, err
	}
	return d, nil
}

// OwnProfile is the game's servers.json profile for one of the creator's servers: install
// device id scope, the list settings' game, build and STUN servers.
func OwnProfile(st *store.Store, id string) (hostproto.ClientProfile, error) {
	cfg, err := st.LoadServer(id)
	if err != nil {
		return hostproto.ClientProfile{}, err
	}
	if !isCreatorRole(cfg.Role) {
		return hostproto.ClientProfile{}, fmt.Errorf("creator: %s is not a creator server", id)
	}
	_, gs, err := st.Settings(id)
	if err != nil {
		return hostproto.ClientProfile{}, err
	}
	return hostproto.ClientProfile{
		ID: cfg.ID, Name: firstNonEmpty(cfg.Title, gs.Title), Host: cfg.PublicHost, Port: cfg.PublicPort,
		ServerKey: cfg.ServerKey, SSL: true, Status: true, Game: gs.Game, Build: gs.Build,
		Region: cfg.Region, STUNServers: gs.StunServers, DeviceIDScope: hostproto.DeviceIDScopeInstall,
	}, nil
}
