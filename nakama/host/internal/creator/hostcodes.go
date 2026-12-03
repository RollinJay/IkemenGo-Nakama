package creator

// Host codes (HOST-XXXX-XXXX-XXXX): a regional host types one with the game folder; its app
// fetches an invite minted for the code from the creator's join service (internal/inbox) and
// sends its reply there as a request, which the creator checks and accepts or declines here.
// A code only lets people ask: approval stays manual, and a code's uses count approvals.
//
// State: creator/host-codes.json and creator/host-requests.json, written private (privfile)
// under the package lock mu, like the other creator files.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Host code statuses. host-codes.json stores open or cancelled; ListHostCodes also reports
// used_up and expired for open codes.
const (
	HostCodeOpen      = "open"
	HostCodeCancelled = "cancelled"
	HostCodeUsedUp    = "used_up"
	HostCodeExpired   = "expired"
)

// Request statuses (host-requests.json and the join service's status answer).
const (
	RequestPending  = "pending"
	RequestApproved = "approved"
	RequestDeclined = "declined"
	RequestExpired  = "expired"
)

// Host code and request limits (spec host codes §1, §3).
const (
	DefaultHostCodeUses = 10
	MaxHostCodeUses     = 100
	DefaultHostCodeTTL  = 30 * 24 * time.Hour
	MaxHostCodeTTL      = hostproto.MaxInviteLifetime
	// MaxOpenHostCodes bounds the codes that can be open at once.
	MaxOpenHostCodes = 100

	MaxPendingRequests        = 100
	MaxPendingRequestsPerIP   = 5
	MaxPendingRequestsPerCode = 50
	// RequestTTL: a request not decided within it expires.
	RequestTTL = 14 * 24 * time.Hour
	// requestKeep: decided and expired records are dropped this long after they arrived.
	requestKeep = 60 * 24 * time.Hour
	// maxRequestRecords bounds host-requests.json (the oldest decided records go first).
	maxRequestRecords = 1000
	// MaxDeclineReason is the longest reason a creator can give the host.
	MaxDeclineReason = 200
	// maxMintedDigests is how many settings digests a code remembers having handed out.
	maxMintedDigests = 8
)

// Errors of the host code functions. The join service answers ErrNoHostCode (and every other
// failure of an unknown code) with one generic message; the specific reasons only go to the
// holder of a code that exists.
var (
	ErrNoHostCode        = errors.New("creator: no such host code")
	ErrHostCodeCancelled = errors.New("this host code was cancelled by the creator")
	ErrHostCodeExpired   = errors.New("this host code has expired")
	ErrHostCodeUsedUp    = errors.New("this host code has been used up")
	ErrNoRequest         = errors.New("creator: no such request")
	ErrTooManyRequests   = errors.New("there are too many requests waiting; try again later")
	// ErrRequestRefused wraps the reasons a request is refused (wrong game, region not
	// allowed, a broken reply): the reply's sender sees the reason.
	ErrRequestRefused = errors.New("the request was refused")
)

// HostCodeRecord is one host code in creator/host-codes.json. The note is private to the
// creator. The plain code is kept so the creator can copy it again.
type HostCodeRecord struct {
	ID        string                   `json:"id"`   // hc_…, the invite_id of its invites
	Code      string                   `json:"code"` // HOST-XXXX-XXXX-XXXX
	Note      string                   `json:"note"`
	Regions   []hostproto.InviteRegion `json:"regions"` // empty: any region
	MaxUses   int                      `json:"max_uses"`
	UsedBy    []string                 `json:"used_by"` // server ids approved through it
	IssuedAt  time.Time                `json:"issued_at"`
	ExpiresAt time.Time                `json:"expires_at"`
	Status    string                   `json:"status"`    // open or cancelled (ListHostCodes: also used_up, expired)
	ServerID  string                   `json:"server_id"` // the creator server whose settings it carries
	// MintedDigests are the settings digests of the invites handed out for it, newest last:
	// a reply made from an earlier one is still accepted, with a warning (as for invites).
	MintedDigests []string `json:"minted_digests,omitempty"`
}

// UsesLeft is how many more hosts can be approved through the code.
func (r HostCodeRecord) UsesLeft() int { return max(0, r.MaxUses-len(r.UsedBy)) }

// state is the code's status at now: cancelled, expired, used_up or open.
func (r HostCodeRecord) state(now time.Time) string {
	switch {
	case r.Status == HostCodeCancelled:
		return HostCodeCancelled
	case !now.Before(r.ExpiresAt):
		return HostCodeExpired
	case r.UsesLeft() == 0:
		return HostCodeUsedUp
	}
	return HostCodeOpen
}

// closedErr is the error for a code that exists but is not open (nil when open).
func (r HostCodeRecord) closedErr(now time.Time) error {
	switch r.state(now) {
	case HostCodeCancelled:
		return ErrHostCodeCancelled
	case HostCodeExpired:
		return ErrHostCodeExpired
	case HostCodeUsedUp:
		return ErrHostCodeUsedUp
	}
	return nil
}

// allowsRegion tells whether a server in region id may use the code.
func (r HostCodeRecord) allowsRegion(id string) bool {
	return len(r.Regions) == 0 || slices.ContainsFunc(r.Regions, func(x hostproto.InviteRegion) bool { return x.ID == id })
}

// HostRequest is one request in creator/host-requests.json: a reply code sent through the
// join service with a host code. IPHash only enforces the per-address limit after a restart
// and is never shown.
type HostRequest struct {
	RequestID   string    `json:"request_id"` // 32 hex: the host's bearer secret for its status
	CodeID      string    `json:"code_id"`
	ReceivedAt  time.Time `json:"received_at"`
	IPHash      string    `json:"ip_hash,omitempty"`
	Reply       string    `json:"reply"` // the IKH1-REP- code; "" once the request was decided or expired
	Status      string    `json:"status"`
	Reason      string    `json:"reason,omitempty"` // the creator's decline reason, shown to the host
	DecidedAt   time.Time `json:"decided_at,omitzero"`
	HostKey     string    `json:"host_key"`
	ServerID    string    `json:"server_id"`
	ServerName  string    `json:"server_name"`
	Operator    string    `json:"operator"`
	Region      string    `json:"region"`
	RegionLabel string    `json:"region_label"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
}

func hostCodesPath(st *store.Store) string    { return st.Path("creator", "host-codes.json") }
func hostRequestsPath(st *store.Store) string { return st.Path("creator", "host-requests.json") }

func loadHostCodes(st *store.Store) ([]HostCodeRecord, error) {
	var out []HostCodeRecord
	if _, err := readJSON(hostCodesPath(st), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func savePrivateJSON(st *store.Store, path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	if err := os.MkdirAll(st.Path("creator"), 0o700); err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	return privfile.Write(path, append(b, '\n'))
}

func saveHostCodes(st *store.Store, recs []HostCodeRecord) error {
	if recs == nil {
		recs = []HostCodeRecord{}
	}
	return savePrivateJSON(st, hostCodesPath(st), recs)
}

func loadRequests(st *store.Store) ([]HostRequest, error) {
	var out []HostRequest
	if _, err := readJSON(hostRequestsPath(st), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func saveRequests(st *store.Store, reqs []HostRequest) error {
	if reqs == nil {
		reqs = []HostRequest{}
	}
	return savePrivateJSON(st, hostRequestsPath(st), reqs)
}

// codeHash is the lookup key of a canonical code.
func codeHash(code string) [32]byte { return sha256.Sum256([]byte(code)) }

// findCode returns the index of the record holding the canonical code, or -1. It looks the
// code up by its hash and compares the stored code in constant time.
func findCode(recs []HostCodeRecord, code string) int {
	byHash := make(map[[32]byte]int, len(recs))
	for i, r := range recs {
		byHash[codeHash(r.Code)] = i
	}
	i, ok := byHash[codeHash(code)]
	if !ok || subtle.ConstantTimeCompare([]byte(recs[i].Code), []byte(code)) != 1 {
		return -1
	}
	return i
}

// HostCodeOptions are what NewHostCode is asked for.
type HostCodeOptions struct {
	ServerID string                   // the creator server whose settings it carries ("" = the list's default server)
	Note     string                   // private, at most 200 characters
	Regions  []hostproto.InviteRegion // empty: any region
	MaxUses  int                      // 0: DefaultHostCodeUses; 1..MaxHostCodeUses
	TTL      time.Duration            // 0: DefaultHostCodeTTL; 1 hour..60 days, never past the publishing key's permission
}

// NewHostCode makes a host code and records it as open in creator/host-codes.json. It mints
// its first invite on the way, so a code that could not be served (no keys, an expired
// publishing key permission, no list address) is refused now rather than when a host tries
// it.
func NewHostCode(st *store.Store, o HostCodeOptions) (HostCodeRecord, error) {
	if o.MaxUses == 0 {
		o.MaxUses = DefaultHostCodeUses
	}
	if o.MaxUses < 1 || o.MaxUses > MaxHostCodeUses {
		return HostCodeRecord{}, fmt.Errorf("creator: a host code can be used 1 to %d times", MaxHostCodeUses)
	}
	if o.TTL == 0 {
		o.TTL = DefaultHostCodeTTL
	}
	if o.TTL < time.Hour || o.TTL > MaxHostCodeTTL {
		return HostCodeRecord{}, fmt.Errorf("creator: a host code is valid for 1 hour to %d days", int(MaxHostCodeTTL/(24*time.Hour)))
	}
	if len(o.Note) > maxNote {
		return HostCodeRecord{}, fmt.Errorf("creator: the note is longer than %d characters", maxNote)
	}
	if err := hostproto.ValidateInviteRegions(o.Regions); err != nil {
		return HostCodeRecord{}, fmt.Errorf("creator: %w", err)
	}
	regions := make([]hostproto.InviteRegion, len(o.Regions))
	for i, r := range o.Regions {
		regions[i] = hostproto.InviteRegion{ID: r.ID, Label: r.Label}
	}
	if o.ServerID == "" {
		ls, err := LoadListState(st)
		if err != nil {
			return HostCodeRecord{}, err
		}
		if ls.DefaultServer == "" {
			return HostCodeRecord{}, ErrNoDefaultServer
		}
		o.ServerID = ls.DefaultServer
	}
	now := time.Now().UTC().Truncate(time.Second)
	rec := HostCodeRecord{
		ID: randomID(hostproto.HostCodeIDPrefix), Code: hostproto.NewHostCode(), Note: o.Note, Regions: regions,
		MaxUses: o.MaxUses, UsedBy: []string{}, IssuedAt: now, ExpiresAt: now.Add(o.TTL), Status: HostCodeOpen,
		ServerID: o.ServerID,
	}
	ls, err := LoadListState(st)
	if err != nil {
		return rec, err
	}
	_, _, d, err := currentDelegation(st, ls.ListID, now)
	if err != nil {
		return rec, err
	}
	if rec.ExpiresAt.After(d.ExpiresAt) {
		rec.ExpiresAt = d.ExpiresAt
	}
	if !rec.ExpiresAt.After(now.Add(time.Hour)) {
		return rec, errors.New("creator: the publishing key's permission ends within the hour; renew it first")
	}
	m, err := mintHostInvite(st, rec, now)
	if err != nil {
		return rec, err
	}
	rec.MintedDigests = []string{m.digest}

	mu.Lock()
	defer mu.Unlock()
	recs, err := loadHostCodes(st)
	if err != nil {
		return rec, err
	}
	open := 0
	for _, r := range recs {
		if r.state(now) == HostCodeOpen {
			open++
		}
		if r.Code == rec.Code || r.ID == rec.ID { // 2^-60: make another one
			return rec, errors.New("creator: please try again")
		}
	}
	if open >= MaxOpenHostCodes {
		return rec, fmt.Errorf("creator: at most %d host codes can be open at once; cancel some first", MaxOpenHostCodes)
	}
	recs = append(recs, rec)
	if err := saveHostCodes(st, recs); err != nil {
		return rec, err
	}
	return rec, nil
}

// ListHostCodes returns the host codes, newest first, with their status at now (open,
// used_up, expired or cancelled).
func ListHostCodes(st *store.Store) ([]HostCodeRecord, error) {
	mu.Lock()
	recs, err := loadHostCodes(st)
	mu.Unlock()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for i := range recs {
		recs[i].Status = recs[i].state(now)
		if recs[i].UsedBy == nil {
			recs[i].UsedBy = []string{}
		}
		if recs[i].Regions == nil {
			recs[i].Regions = []hostproto.InviteRegion{}
		}
	}
	slices.Reverse(recs)
	return recs, nil
}

// CancelHostCode cancels a host code: its invite and requests sent with it are refused from
// now on (pending ones stay for the creator to decide; accepting them is refused).
func CancelHostCode(st *store.Store, id string) error {
	mu.Lock()
	defer mu.Unlock()
	recs, err := loadHostCodes(st)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(recs, func(r HostCodeRecord) bool { return r.ID == id })
	if i < 0 {
		return ErrNoHostCode
	}
	recs[i].Status = HostCodeCancelled
	forgetMinted(id)
	return saveHostCodes(st, recs)
}

// OpenHostCodes tells how many host codes are open at now (the join service serves codes only
// while one is).
func OpenHostCodes(st *store.Store) (int, error) {
	mu.Lock()
	recs, err := loadHostCodes(st)
	mu.Unlock()
	if err != nil {
		return 0, err
	}
	n, now := 0, time.Now()
	for _, r := range recs {
		if r.state(now) == HostCodeOpen {
			n++
		}
	}
	return n, nil
}

// lookupOpenCode normalizes code and returns its record when it is open. An unknown or
// malformed code gives ErrNoHostCode; a code that exists but is closed gives its reason.
func lookupOpenCode(st *store.Store, code string, now time.Time) (HostCodeRecord, error) {
	canon, err := hostproto.NormalizeHostCode(code)
	if err != nil {
		return HostCodeRecord{}, ErrNoHostCode
	}
	mu.Lock()
	recs, err := loadHostCodes(st)
	mu.Unlock()
	if err != nil {
		return HostCodeRecord{}, err
	}
	i := findCode(recs, canon)
	if i < 0 {
		return HostCodeRecord{}, ErrNoHostCode
	}
	if err := recs[i].closedErr(now); err != nil {
		return recs[i], err
	}
	return recs[i], nil
}

// CheckHostCode tells whether code is an open host code: nil, ErrNoHostCode (unknown or
// malformed), or the reason a code that exists is closed. The join service asks it before it
// reads a request's body.
func CheckHostCode(st *store.Store, code string) error {
	_, err := lookupOpenCode(st, code, time.Now().UTC().Truncate(time.Second))
	return err
}

// minted is a cached invite of a host code.
type minted struct {
	key     string // what it was made from: settings, keys, list addresses, delegation
	code    string // IKH1-INV-…
	digest  string // its settings digest
	expires time.Time
}

var (
	mintMu    sync.Mutex
	mintCache = map[string]minted{} // by code id
)

func forgetMinted(id string) {
	mintMu.Lock()
	delete(mintCache, id)
	mintMu.Unlock()
}

// HostInvite returns the invite for a host code (an IKH1-INV- code): an Invite signed with the
// publishing key exactly as NewInvite makes them, with invite_id the code's id, no suggested
// region, the code's regions, and expires_at the earlier of the code's expiry and the
// publishing key permission's. It is minted on demand and cached per code until the settings,
// the keys, the list addresses or the delegation change. A code that is unknown or malformed
// gives ErrNoHostCode; one that exists but is closed gives ErrHostCodeCancelled,
// ErrHostCodeExpired or ErrHostCodeUsedUp. The record returned holds the code's id, regions
// and server; callers never log its Code.
func HostInvite(st *store.Store, code string) (string, HostCodeRecord, error) {
	now := time.Now().UTC().Truncate(time.Second)
	rec, err := lookupOpenCode(st, code, now)
	if err != nil {
		return "", rec, err
	}
	m, err := mintHostInvite(st, rec, now)
	if err != nil {
		return "", rec, err
	}
	if !slices.Contains(rec.MintedDigests, m.digest) {
		mu.Lock()
		if recs, err := loadHostCodes(st); err == nil {
			if i := slices.IndexFunc(recs, func(r HostCodeRecord) bool { return r.ID == rec.ID }); i >= 0 {
				d := append(recs[i].MintedDigests, m.digest)
				if len(d) > maxMintedDigests {
					d = d[len(d)-maxMintedDigests:]
				}
				recs[i].MintedDigests = d
				if err := saveHostCodes(st, recs); err != nil {
					Log("host codes: %v", err)
				}
			}
		}
		mu.Unlock()
	}
	return m.code, rec, nil
}

// mintHostInvite returns the cached invite of rec, or signs a new one.
func mintHostInvite(st *store.Store, rec HostCodeRecord, now time.Time) (minted, error) {
	cfg, err := st.LoadServer(rec.ServerID)
	if err != nil {
		return minted{}, err
	}
	if !isCreatorRole(cfg.Role) {
		return minted{}, fmt.Errorf("creator: %s is not a creator server", rec.ServerID)
	}
	raw, gs, err := st.Settings(rec.ServerID)
	if err != nil {
		return minted{}, err
	}
	ls, err := LoadListState(st)
	if err != nil {
		return minted{}, err
	}
	if len(ls.ListURLs) == 0 {
		return minted{}, errors.New("creator: the list has no address yet (SetDefaultServer)")
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return minted{}, err
	}
	if len(ck.Roots) == 0 {
		return minted{}, errors.New("creator: no root key yet; set up the keys first")
	}
	priv, deleg, d, err := currentDelegation(st, ls.ListID, now)
	if err != nil {
		return minted{}, err
	}
	if !d.Allows(hostproto.ScopeInvite) {
		return minted{}, errors.New("creator: the delegation does not allow signing invites")
	}
	inv := hostproto.Invite{
		V:              1,
		InviteID:       rec.ID,
		ListID:         ls.ListID,
		CreatorName:    gs.CreatorName,
		CreatorKeys:    slices.Clone(ck.Roots),
		RecoveryKeys:   slices.Clone(ck.Recovery),
		ListURLs:       slices.Clone(ls.ListURLs),
		Region:         hostproto.InviteRegion{},
		Regions:        slices.Clone(rec.Regions),
		Settings:       json.RawMessage(raw),
		SettingsDigest: hostproto.SettingsDigest(raw),
	}
	if inv.RecoveryKeys == nil {
		inv.RecoveryKeys = []string{}
	}
	// The cache key: every input of the invite but its times, and the delegation.
	keyJSON, err := json.Marshal(inv)
	if err != nil {
		return minted{}, err
	}
	h := sha256.New()
	h.Write(keyJSON)
	h.Write(hostproto.MarshalEnvelope(*deleg))
	h.Write([]byte(rec.ExpiresAt.UTC().Format(time.RFC3339)))
	key := hex.EncodeToString(h.Sum(nil))
	mintMu.Lock()
	c, ok := mintCache[rec.ID]
	mintMu.Unlock()
	if ok && c.key == key && now.Add(time.Minute).Before(c.expires) {
		return c, nil
	}

	inv.IssuedAt = now
	inv.ExpiresAt = rec.ExpiresAt
	if inv.ExpiresAt.After(d.ExpiresAt) {
		inv.ExpiresAt = d.ExpiresAt
	}
	if !inv.ExpiresAt.After(now) {
		return minted{}, ErrHostCodeExpired
	}
	if err := inv.Validate(now); err != nil {
		return minted{}, fmt.Errorf("creator: %w", err)
	}
	payload, err := json.Marshal(inv)
	if err != nil {
		return minted{}, err
	}
	secrets, err := publicinfo.KnownSecrets(st)
	if err != nil {
		return minted{}, err
	}
	if err := hostproto.RejectSecrets(payload, secrets); err != nil {
		return minted{}, fmt.Errorf("creator: invite: %w", err)
	}
	env, err := hostproto.Sign(hostproto.KindInvite, payload, priv)
	if err != nil {
		return minted{}, err
	}
	env.Delegation = deleg
	// Self-check: a host's app trusting this creator's keys must accept it.
	a, err := creatorAnchors(st, ls.ListID)
	if err != nil {
		return minted{}, err
	}
	if _, err := hostproto.OpenInviteTrusted(env, a, hostproto.TrustState{}, now); err != nil {
		return minted{}, fmt.Errorf("creator: the host code's invite would be refused: %w", err)
	}
	code, err := hostproto.EncodeCode(env)
	if err != nil {
		return minted{}, err
	}
	m := minted{key: key, code: code, digest: inv.SettingsDigest, expires: inv.ExpiresAt}
	mintMu.Lock()
	mintCache[rec.ID] = m
	mintMu.Unlock()
	return m, nil
}

// IPHash is the stored form of a requester's address: sha256(ip + list id), so the per-address
// limit survives a restart without keeping the address.
func IPHash(ip, listID string) string {
	sum := sha256.Sum256([]byte(ip + "\x00" + listID))
	return hex.EncodeToString(sum[:])
}

// expireRequests marks pending requests older than RequestTTL expired and drops old records.
// It reports whether anything changed.
func expireRequests(reqs []HostRequest, now time.Time) ([]HostRequest, bool) {
	changed := false
	for i := range reqs {
		if reqs[i].Status == RequestPending && now.Sub(reqs[i].ReceivedAt) > RequestTTL {
			reqs[i].Status, reqs[i].DecidedAt, reqs[i].Reply = RequestExpired, now, ""
			changed = true
		}
	}
	n := len(reqs)
	reqs = slices.DeleteFunc(reqs, func(r HostRequest) bool {
		return r.Status != RequestPending && now.Sub(r.ReceivedAt) > requestKeep
	})
	for len(reqs) > maxRequestRecords {
		i := slices.IndexFunc(reqs, func(r HostRequest) bool { return r.Status != RequestPending })
		if i < 0 {
			break
		}
		reqs = slices.Delete(reqs, i, i+1)
	}
	return reqs, changed || len(reqs) != n
}

// AddRequest stores a reply code sent with a host code (the join service's POST request). The
// code must be open; the reply must open (OpenReply: its signature, fields and consent; a
// reserved name is left to the creator), answer this code (invite_id), be for this list and
// be in a region the code allows. A pending request from the same host key and server id is
// replaced (it keeps its request id); otherwise the caps apply: MaxPendingRequests in all,
// MaxPendingRequestsPerCode per code and MaxPendingRequestsPerIP per address (by IPHash).
// A request does not use the code up; approval does. ip is only hashed.
func AddRequest(st *store.Store, code, reply, ip string) (HostRequest, error) {
	now := time.Now().UTC().Truncate(time.Second)
	rec, err := lookupOpenCode(st, code, now)
	if err != nil {
		return HostRequest{}, err
	}
	env, err := hostproto.DecodeCode(reply)
	if err != nil || env.Format != hostproto.KindReply {
		return HostRequest{}, fmt.Errorf("%w: this is not a reply code", ErrRequestRefused)
	}
	r, err := hostproto.OpenReply(env)
	if err != nil && !errors.Is(err, hostproto.ErrReservedName) {
		return HostRequest{}, fmt.Errorf("%w: %v", ErrRequestRefused, err)
	}
	if r.InviteID != rec.ID {
		return HostRequest{}, fmt.Errorf("%w: the reply was made for another invite", ErrRequestRefused)
	}
	if !rec.allowsRegion(r.Server.Region) {
		return HostRequest{}, fmt.Errorf("%w: this host code is not for region %q", ErrRequestRefused, r.Server.Region)
	}

	mu.Lock()
	defer mu.Unlock()
	ls, err := loadList(st)
	if err != nil {
		return HostRequest{}, err
	}
	if r.ListID != ls.ListID {
		return HostRequest{}, fmt.Errorf("%w: the reply is for another game's list", ErrRequestRefused)
	}
	reqs, err := loadRequests(st)
	if err != nil {
		return HostRequest{}, err
	}
	codes, err := loadHostCodes(st)
	if err != nil {
		return HostRequest{}, err
	}
	// Pending requests of a code that is no longer open can never be added: they do not
	// count towards the caps, so cancelling a code that leaked frees the room its requests
	// took (they stay listed for the creator to decline).
	open := map[string]bool{}
	for _, c := range codes {
		if c.state(now) == HostCodeOpen {
			open[c.ID] = true
		}
	}
	reqs, _ = expireRequests(reqs, now)
	ipHash := IPHash(ip, ls.ListID)
	req := HostRequest{
		CodeID: rec.ID, ReceivedAt: now, IPHash: ipHash, Reply: strings.TrimSpace(reply), Status: RequestPending,
		HostKey: r.HostKey, ServerID: r.Server.ID, ServerName: r.Server.Name, Operator: r.Operator,
		Region: r.Server.Region, RegionLabel: r.Server.RegionLabel, Host: r.Server.Host, Port: r.Server.Port,
	}
	if i := slices.IndexFunc(reqs, func(x HostRequest) bool {
		return x.Status == RequestPending && x.HostKey == r.HostKey && x.ServerID == r.Server.ID
	}); i >= 0 {
		req.RequestID = reqs[i].RequestID
		reqs[i] = req
	} else {
		total, perIP, perCode := 0, 0, 0
		for _, x := range reqs {
			if x.Status != RequestPending || !open[x.CodeID] {
				continue
			}
			total++
			if x.IPHash == ipHash {
				perIP++
			}
			if x.CodeID == rec.ID {
				perCode++
			}
		}
		if total >= MaxPendingRequests || perIP >= MaxPendingRequestsPerIP || perCode >= MaxPendingRequestsPerCode {
			return HostRequest{}, ErrTooManyRequests
		}
		req.RequestID = randomHex16()
		reqs = append(reqs, req)
	}
	if err := saveRequests(st, reqs); err != nil {
		return HostRequest{}, err
	}
	return req, nil
}

// ReplyDigest is the hex sha256 of a reply code (surrounding spaces ignored).
func ReplyDigest(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

// randomHex16 is 16 random bytes in hex (128 bits).
func randomHex16() string {
	id := randomID("")
	return id + randomID("")
}

// ListRequests returns the requests, newest first, without their address hashes.
func ListRequests(st *store.Store) ([]HostRequest, error) {
	mu.Lock()
	defer mu.Unlock()
	reqs, err := loadRequests(st)
	if err != nil {
		return nil, err
	}
	reqs, changed := expireRequests(reqs, time.Now().UTC().Truncate(time.Second))
	if changed {
		if err := saveRequests(st, reqs); err != nil {
			return nil, err
		}
	}
	out := slices.Clone(reqs)
	for i := range out {
		out[i].IPHash = ""
	}
	slices.SortStableFunc(out, func(a, b HostRequest) int { return b.ReceivedAt.Compare(a.ReceivedAt) })
	return out, nil
}

// PendingRequests is the number of requests waiting for the creator (the UI's badge).
func PendingRequests(st *store.Store) (int, error) {
	reqs, err := ListRequests(st)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range reqs {
		if r.Status == RequestPending {
			n++
		}
	}
	return n, nil
}

// GetRequest returns one request by id (without its address hash).
func GetRequest(st *store.Store, id string) (HostRequest, error) {
	reqs, err := ListRequests(st)
	if err != nil {
		return HostRequest{}, err
	}
	if i := findRequest(reqs, id); i >= 0 {
		return reqs[i], nil
	}
	return HostRequest{}, ErrNoRequest
}

// findRequest finds a request id, comparing in constant time (the id is the host's secret).
func findRequest(reqs []HostRequest, id string) int {
	if len(id) != 32 {
		return -1
	}
	found := -1
	for i, r := range reqs {
		if subtle.ConstantTimeCompare([]byte(r.RequestID), []byte(id)) == 1 {
			found = i
		}
	}
	return found
}

// CleanReason makes a decline reason fit to show the host: control characters become spaces,
// spaces are collapsed, at most MaxDeclineReason characters.
func CleanReason(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("creator: the reason is not text")
	}
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == ' ' || r == ' ' || unicode.Is(unicode.Bidi_Control, r)
	}), " ")
	if utf8.RuneCountInString(s) > MaxDeclineReason {
		return "", fmt.Errorf("creator: the reason is longer than %d characters", MaxDeclineReason)
	}
	return s, nil
}

// DeclineRequest declines a pending request; reason (optional, at most 200 characters) is
// what the host sees.
func DeclineRequest(st *store.Store, id, reason string) error {
	reason, err := CleanReason(reason)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	reqs, err := loadRequests(st)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	reqs, _ = expireRequests(reqs, now)
	i := findRequest(reqs, id)
	if i < 0 {
		return ErrNoRequest
	}
	if reqs[i].Status != RequestPending {
		return fmt.Errorf("creator: the request is %s already", reqs[i].Status)
	}
	// The reply itself is only needed while the request waits (a decided request's record
	// stays small: the join service reads the file for every status question).
	reqs[i].Status, reqs[i].Reason, reqs[i].DecidedAt, reqs[i].Reply = RequestDeclined, reason, now, ""
	return saveRequests(st, reqs)
}

// RequestStatus is what the host polls: the request's status and, when declined, the
// creator's reason. An unknown id gives ErrNoRequest.
func RequestStatus(st *store.Store, id string) (status, reason string, err error) {
	mu.Lock()
	defer mu.Unlock()
	reqs, err := loadRequests(st)
	if err != nil {
		return "", "", err
	}
	reqs, changed := expireRequests(reqs, time.Now().UTC().Truncate(time.Second))
	if changed {
		if err := saveRequests(st, reqs); err != nil {
			return "", "", err
		}
	}
	i := findRequest(reqs, id)
	if i < 0 {
		return "", "", ErrNoRequest
	}
	return reqs[i].Status, reqs[i].Reason, nil
}

// markApproved marks the pending requests of (code id, host key, server id) approved. The
// caller holds mu.
func markApproved(st *store.Store, codeID, hostKey, serverID string, now time.Time) error {
	reqs, err := loadRequests(st)
	if err != nil {
		return err
	}
	changed := false
	for i, r := range reqs {
		if r.Status == RequestPending && r.CodeID == codeID && r.HostKey == hostKey && r.ServerID == serverID {
			reqs[i].Status, reqs[i].DecidedAt, reqs[i].Reply = RequestApproved, now, ""
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return saveRequests(st, reqs)
}
