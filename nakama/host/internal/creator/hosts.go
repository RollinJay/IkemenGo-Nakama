package creator

import (
	"context"
	"errors"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// PollResult is the last poll of one listed host (creator/hosts-status.json).
type PollResult struct {
	ServerID      string    `json:"server_id"`
	HostKey       string    `json:"host_key"`
	PolledAt      time.Time `json:"polled_at"`
	Healthy       bool      `json:"healthy"`
	InfoOK        bool      `json:"info_ok"`
	KeyOK         bool      `json:"key_ok"`
	DigestMatch   bool      `json:"digest_match"` // settings and modules digests as reported equal the list's
	MirroredSeq   int64     `json:"mirrored_seq"` // list_seq the host reports
	CreatorSeenAt time.Time `json:"creator_seen_at,omitzero"`
	RTTMillis     int64     `json:"rtt_ms"`
	Problem       string    `json:"problem,omitempty"`
}

// HostStatus is one row of the Hosts table (§1.4 step 3): a list entry and its last poll.
type HostStatus struct {
	Entry hostproto.ServerEntry `json:"entry"`
	Own   bool                  `json:"own"` // one of the creator's own servers (not polled)
	Poll  *PollResult           `json:"poll,omitempty"`
}

func loadPolls(st *store.Store) ([]PollResult, error) {
	var out []PollResult
	_, err := readJSON(st.Path("creator", "hosts-status.json"), &out)
	return out, err
}

// HostsStatus returns every entry of the current list (own servers first) with its last poll.
func HostsStatus(st *store.Store) ([]HostStatus, error) {
	ls, err := LoadListState(st)
	if err != nil {
		return nil, err
	}
	polls, err := loadPolls(st)
	if err != nil {
		return nil, err
	}
	l, err := buildList(st, ls)
	if errors.Is(err, ErrNoDefaultServer) {
		l.Servers = ls.Entries
	} else if err != nil {
		return nil, err
	}
	regional := map[string]bool{}
	for _, e := range ls.Entries {
		regional[e.ID] = true
	}
	var out []HostStatus
	for _, e := range l.Servers {
		hs := HostStatus{Entry: e, Own: !regional[e.ID]}
		for i := range polls {
			if polls[i].ServerID == e.ID && polls[i].HostKey == e.HostKey {
				p := polls[i]
				hs.Poll = &p
			}
		}
		out = append(out, hs)
	}
	return out, nil
}

// PollHosts probes every regional entry once through p and stores the results in
// creator/hosts-status.json. Each host is identified by (host key, server id).
func PollHosts(ctx context.Context, st *store.Store, p probe.Prober) ([]PollResult, error) {
	ls, err := LoadListState(st)
	if err != nil {
		return nil, err
	}
	var gs hostproto.GameSettings
	var digest string
	if ls.DefaultServer != "" {
		raw, s, err := st.Settings(ls.DefaultServer)
		if err != nil {
			return nil, err
		}
		gs, digest = s, hostproto.SettingsDigest(raw)
	}
	var out []PollResult
	for _, e := range ls.Entries {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		r := PollResult{ServerID: e.ID, HostKey: e.HostKey, PolledAt: time.Now().UTC().Truncate(time.Second)}
		hk, err := hostproto.ParsePublicKey(e.HostKey)
		if err != nil {
			r.Problem = err.Error()
			out = append(out, r)
			continue
		}
		res, err := p.Check(ctx, e.Host, e.Port, e.ServerKey, hk)
		if err != nil {
			r.Problem = err.Error()
			out = append(out, r)
			continue
		}
		r.Healthy, r.KeyOK, r.RTTMillis = res.HealthOK, res.Key == probe.KeyOK, res.RTT.Milliseconds()
		switch {
		case !res.HealthOK:
			r.Problem = "healthcheck: " + res.HealthError
		case res.Info == nil:
			r.Problem = "info.json: " + res.InfoError
		case !r.KeyOK:
			r.Problem = "server key: " + res.KeyError
		}
		if res.Info != nil {
			x := res.Info
			want := expectedInfo{ServerID: e.ID, Host: e.Host, ListID: ls.ListID}
			if diffs := want.compare(*x); len(diffs) > 0 {
				r.Problem = "info.json: " + diffs[0]
			} else {
				r.InfoOK = true
			}
			r.DigestMatch = x.SettingsDigest == digest && x.ModulesDigest == gs.Modules.Digest
			r.MirroredSeq, r.CreatorSeenAt = x.ListSeq, x.CreatorSeenAt
		}
		out = append(out, r)
	}
	mu.Lock()
	defer mu.Unlock()
	if out == nil {
		out = []PollResult{}
	}
	return out, writeJSON(st.Path("creator", "hosts-status.json"), out)
}

// pollEvery is PollJob's period (a variable for tests).
var pollEvery = 10 * time.Minute

// PollJob returns the job that polls every regional host every 10 minutes (§2.4.3) through p,
// which in the program is built on safehttp, so a host re-pointed at a private address later
// is refused at dial time.
func PollJob(st *store.Store, p probe.Prober) Job { return &pollJob{st: st, p: p} }

type pollJob struct {
	st *store.Store
	p  probe.Prober
}

func (j *pollJob) Name() string { return "poll-hosts" }

func (j *pollJob) Run(ctx context.Context) error {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		if _, err := PollHosts(ctx, j.st, j.p); err != nil && ctx.Err() == nil {
			Log("poll hosts: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
