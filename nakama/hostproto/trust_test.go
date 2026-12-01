package hostproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// testdata/trust.json is a table of VerifyList scenarios shared with the
// engine (T3) and the host app (T4) tests. Each scenario has anchors (key
// strings), a starting state and steps; each step feeds one envelope to
// VerifyList at "now", says whether it is accepted, and gives the state
// after it (unchanged when rejected). Run the steps in order, carrying the
// state forward.

type trustFile struct {
	Comment   string          `json:"comment"`
	Scenarios []trustScenario `json:"scenarios"`
}

type trustScenario struct {
	Name    string       `json:"name"`
	Anchors trustAnchors `json:"anchors"`
	State   TrustState   `json:"state"`
	Steps   []trustStep  `json:"steps"`
}

type trustAnchors struct {
	Roots    []string `json:"roots"`
	Recovery []string `json:"recovery"`
	ListID   string   `json:"list_id"`
	MinSeq   int64    `json:"min_seq"`
}

type trustStep struct {
	Note     string     `json:"note"`
	Now      time.Time  `json:"now"`
	Envelope Envelope   `json:"envelope"`
	Accept   bool       `json:"accept"`
	State    TrustState `json:"state"`
}

func (a trustAnchors) anchors(t testing.TB) TrustAnchors {
	roots, err := ParsePublicKeys(a.Roots)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := ParsePublicKeys(a.Recovery)
	if err != nil {
		t.Fatal(err)
	}
	return TrustAnchors{Roots: roots, Recovery: rec, ListID: a.ListID, MinSeq: a.MinSeq}
}

// trustGen builds the scenarios, computing each step's expected state by
// rule (not by calling VerifyList), so the file is an independent record.
type trustGen struct {
	t         testing.TB
	scenarios []trustScenario
	cur       *trustScenario
	state     TrustState
}

var (
	kRoot1    = testKey("root1")
	kRoot2    = testKey("root2")
	kRoot3    = testKey("root3")
	kRecovery = testKey("recovery")
	kPub1     = testKey("publishing1")
	kPub2     = testKey("publishing2")
	kStranger = testKey("stranger")
)

var s0 = t0.Unix()

func (g *trustGen) scenario(name string, roots, recovery []ed25519.PrivateKey, minSeq int64) {
	var r, rc []string
	for _, k := range roots {
		r = append(r, keyText(k))
	}
	for _, k := range recovery {
		rc = append(rc, keyText(k))
	}
	g.scenarios = append(g.scenarios, trustScenario{
		Name:    name,
		Anchors: trustAnchors{Roots: r, Recovery: rc, ListID: testListID, MinSeq: minSeq},
		State:   TrustState{LearnedRoots: []string{}, Revoked: []string{}},
	})
	g.cur = &g.scenarios[len(g.scenarios)-1]
	g.state = g.cur.State
}

// accept records an accepted step whose state becomes next.
func (g *trustGen) accept(note string, now time.Time, e Envelope, next TrustState) {
	g.cur.Steps = append(g.cur.Steps, trustStep{Note: note, Now: now, Envelope: e, Accept: true, State: next})
	g.state = next
}

// reject records a rejected step (the state stays).
func (g *trustGen) reject(note string, now time.Time, e Envelope) {
	g.cur.Steps = append(g.cur.Steps, trustStep{Note: note, Now: now, Envelope: e, Accept: false, State: g.state})
}

// st is the state after accepting payload signed (deciding key) by signer.
func (g *trustGen) st(payload []byte, seq int64, signer ed25519.PrivateKey, learned, revoked []string) TrustState {
	if learned == nil {
		learned = []string{}
	}
	if revoked == nil {
		revoked = []string{}
	}
	return TrustState{LearnedRoots: learned, Revoked: revoked, Seq: seq, PayloadHash: payloadHash(payload), Signer: keyText(signer)}
}

func (g *trustGen) list(seq int64, issued time.Time, next, revoked []string) []byte {
	return listPayload(g.t, testListID, seq, issued, next, revoked)
}

func (g *trustGen) signed(payload []byte, keys ...ed25519.PrivateKey) Envelope {
	return mustSign(g.t, KindServerList, payload, keys...)
}

func (g *trustGen) delegated(payload []byte, pub ed25519.PrivateKey, deleg *Envelope) Envelope {
	e := mustSign(g.t, KindServerList, payload, pub)
	e.Delegation = deleg
	return e
}

func (g *trustGen) deleg(signer, pub ed25519.PrivateKey) *Envelope {
	return delegationEnv(g.t, signer, pub, testListID, t0.Add(-10*day), t0.Add(100*day), ScopeList, ScopeInvite)
}

func keys(ks ...ed25519.PrivateKey) []string {
	out := []string{}
	for _, k := range ks {
		out = append(out, keyText(k))
	}
	return out
}

func buildTrustFile(t testing.TB) trustFile {
	g := &trustGen{t: t}
	roots := []ed25519.PrivateKey{kRoot1}
	rec := []ed25519.PrivateKey{kRecovery}
	h := time.Hour

	g.scenario("delegated list accepted", roots, rec, 0)
	p := g.list(s0, t0, nil, nil)
	g.accept("publishing key with a root-signed delegation", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)), g.st(p, s0, kPub1, nil, nil))
	p2 := g.list(s0+60, t0.Add(time.Minute), nil, nil)
	g.accept("a recovery-signed delegation works too", t0.Add(2*time.Minute), g.delegated(p2, kPub2, g.deleg(kRecovery, kPub2)), g.st(p2, s0+60, kPub2, nil, nil))

	g.scenario("delegation validity window", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	expired := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-121*day), t0.Add(-25*h), ScopeList)
	g.reject("delegation expired more than a day ago", t0, g.delegated(p, kPub1, expired))
	grace := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-100*day), t0.Add(-12*h), ScopeList)
	g.accept("delegation expired 12 hours ago (one day of grace)", t0, g.delegated(p, kPub1, grace), g.st(p, s0, kPub1, nil, nil))
	p = g.list(s0+10, t0.Add(10*time.Second), nil, nil)
	early := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(2*day), t0.Add(30*day), ScopeList)
	g.reject("delegation issued two days from now", t0.Add(time.Minute), g.delegated(p, kPub1, early))

	g.scenario("delegated list issued outside its delegation", roots, rec, 0)
	p = listPayload(t, testListID, t0.Add(-3*day).Unix(), t0.Add(-3*day), nil, nil)
	fresh := delegationEnv(t, kRoot1, kPub1, testListID, t0, t0.Add(100*day), ScopeList)
	g.reject("list issued three days before the delegation", t0, g.delegated(p, kPub1, fresh))
	p = listPayload(t, testListID, t0.Add(-23*h).Unix(), t0.Add(-23*h), nil, nil)
	g.accept("list issued 23 hours before the delegation (one day of grace)", t0, g.delegated(p, kPub1, fresh), g.st(p, t0.Add(-23*h).Unix(), kPub1, nil, nil))

	g.scenario("delegation for another list, scope or signer refused", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	g.reject("delegation names another list_id", t0, g.delegated(p, kPub1, delegationEnv(t, kRoot1, kPub1, "lst_0000000000000001", t0.Add(-day), t0.Add(30*day), ScopeList)))
	g.reject("delegation scope is invite only", t0, g.delegated(p, kPub1, delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(30*day), ScopeInvite)))
	g.reject("delegation signed by an unknown key", t0, g.delegated(p, kPub1, g.deleg(kStranger, kPub1)))
	g.reject("delegation for another publishing key", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub2)))
	g.reject("publishing key without a delegation", t0, g.signed(p, kPub1))

	g.scenario("delegated list cannot change keys", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), nil)
	g.reject("delegated list with keys.next", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))
	p = g.list(s0, t0, nil, keys(kPub2))
	g.reject("delegated list with keys.revoked", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))

	g.scenario("learned root cannot add keys", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), nil)
	g.accept("shipped root adds root2", t0, g.signed(p, kRoot1), g.st(p, s0, kRoot1, keys(kRoot2), nil))
	p = g.list(s0+1, t0.Add(time.Second), keys(kRoot3), nil)
	g.accept("learned root2 names root3 in keys.next: list used, root3 not learned", t0, g.signed(p, kRoot2), g.st(p, s0+1, kRoot2, keys(kRoot2), nil))
	p = g.list(s0+2, t0.Add(2*time.Second), nil, nil)
	g.reject("root3 is not trusted", t0, g.signed(p, kRoot3))
	p = g.list(s0+3, t0.Add(3*time.Second), nil, nil)
	g.accept("a delegation by the learned root works", t0, g.delegated(p, kPub1, g.deleg(kRoot2, kPub1)), g.st(p, s0+3, kPub1, keys(kRoot2), nil))

	g.scenario("learned root revocations", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), nil)
	g.accept("shipped root adds root2", t0, g.signed(p, kRoot1), g.st(p, s0, kRoot1, keys(kRoot2), nil))
	p = g.list(s0+1, t0.Add(time.Second), nil, keys(kRoot1))
	g.reject("learned root revokes a shipped root", t0, g.signed(p, kRoot2))
	p = g.list(s0+2, t0.Add(2*time.Second), nil, keys(kPub1))
	g.accept("learned root revokes a publishing key", t0, g.signed(p, kRoot2), g.st(p, s0+2, kRoot2, keys(kRoot2), keys(kPub1)))
	p = g.list(s0+3, t0.Add(3*time.Second), nil, nil)
	g.reject("the revoked publishing key signs with a fresh delegation", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))
	p = g.list(s0+4, t0.Add(4*time.Second), nil, keys(kPub1))
	g.accept("revoking an already revoked key again changes nothing", t0, g.signed(p, kRoot1), g.st(p, s0+4, kRoot1, keys(kRoot2), keys(kPub1)))

	g.scenario("recovery key cannot be revoked", roots, rec, 0)
	p = g.list(s0, t0, nil, keys(kRecovery))
	g.reject("shipped root revokes the recovery key", t0, g.signed(p, kRoot1))
	g.reject("the recovery key revokes itself", t0, g.signed(p, kRecovery))
	p = g.list(s0, t0, keys(kRecovery), nil)
	g.reject("keys.next names the recovery key", t0, g.signed(p, kRoot1))

	g.scenario("only recovery revokes roots", []ed25519.PrivateKey{kRoot1, kRoot2}, rec, 0)
	p = g.list(s0, t0, nil, keys(kRoot2))
	g.reject("shipped root1 revokes shipped root2", t0, g.signed(p, kRoot1))
	p = g.list(s0, t0, nil, keys(kRoot1))
	g.reject("a list revokes its own signing key", t0, g.signed(p, kRoot1))

	g.scenario("recovery revokes a stolen root", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	g.accept("normal delegated list", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)), g.st(p, s0, kPub1, nil, nil))
	p = g.list(s0+10, t0.Add(10*time.Second), keys(kRoot2), keys(kRoot1, kPub1))
	g.accept("recovery revokes root1 and its publishing key, adds root2", t0.Add(time.Minute), g.signed(p, kRecovery), g.st(p, s0+10, kRecovery, keys(kRoot2), keys(kRoot1, kPub1)))
	p = g.list(s0+20, t0.Add(20*time.Second), nil, nil)
	g.reject("a later list by the revoked root", t0.Add(time.Minute), g.signed(p, kRoot1))
	g.reject("a later list delegated by the revoked root", t0.Add(time.Minute), g.delegated(p, kPub2, g.deleg(kRoot1, kPub2)))
	p = g.list(s0+30, t0.Add(30*time.Second), nil, keys(kRoot2))
	g.reject("the stolen root revokes the new root back", t0.Add(time.Minute), g.signed(p, kRoot1))
	p = g.list(s0+40, t0.Add(40*time.Second), nil, nil)
	g.accept("a list delegated by the new root", t0.Add(time.Minute), g.delegated(p, kPub2, g.deleg(kRoot2, kPub2)), g.st(p, s0+40, kPub2, keys(kRoot2), keys(kRoot1, kPub1)))

	g.scenario("seq and clock bounds", roots, rec, 0)
	p = g.list(math.MaxInt64, t0, nil, nil)
	g.reject("seq 2^63-1", t0, g.signed(p, kRoot1))
	p = g.list(s0+86401, t0, nil, nil)
	g.reject("seq more than a day after issued_at", t0, g.signed(p, kRoot1))
	p = g.list(t0.Add(2*day).Unix(), t0.Add(2*day), nil, nil)
	g.reject("issued_at two days ahead", t0, g.signed(p, kRoot1))
	p = g.list(s0+86400, t0, nil, nil)
	g.accept("seq exactly a day after issued_at", t0, g.signed(p, kRoot1), g.st(p, s0+86400, kRoot1, nil, nil))

	g.scenario("min_seq", roots, rec, s0+100)
	p = g.list(s0, t0, nil, nil)
	g.reject("seq below the game's min_seq", t0, g.signed(p, kRecovery))
	p = g.list(s0+100, t0, nil, nil)
	g.accept("seq equal to min_seq", t0, g.signed(p, kRoot1), g.st(p, s0+100, kRoot1, nil, nil))

	g.scenario("rollback", roots, rec, 0)
	p = g.list(s0+500, t0, nil, nil)
	g.accept("delegated list seq s0+500", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)), g.st(p, s0+500, kPub1, nil, nil))
	p = g.list(s0+100, t0, nil, nil)
	g.reject("lower seq, delegated", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))
	g.reject("lower seq, root-signed, not revoking the cached signer", t0, g.signed(p, kRoot1))
	p = g.list(s0+100, t0, nil, keys(kPub2))
	g.reject("lower seq, root-signed, revoking another key", t0, g.signed(p, kRoot1))
	p = g.list(s0+200, t0, nil, nil)
	g.accept("lower seq, recovery-signed", t0, g.signed(p, kRecovery), g.st(p, s0+200, kRecovery, nil, nil))

	g.scenario("stolen publishing key pushed seq ahead", roots, rec, 0)
	p = g.list(s0+86000, t0, nil, nil)
	g.accept("stolen publishing key publishes seq s0+86000", t0, g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)), g.st(p, s0+86000, kPub1, nil, nil))
	p = g.list(s0+100, t0.Add(100*time.Second), nil, keys(kPub1))
	g.accept("root revokes the cached signer with a lower seq", t0.Add(200*time.Second), g.signed(p, kRoot1), g.st(p, s0+100, kRoot1, nil, keys(kPub1)))
	p = g.list(s0+86400, t0, nil, nil)
	g.reject("the revoked publishing key tries again", t0.Add(200*time.Second), g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))
	p = g.list(s0+300, t0.Add(300*time.Second), nil, nil)
	g.accept("the new publishing key continues", t0.Add(300*time.Second), g.delegated(p, kPub2, g.deleg(kRoot1, kPub2)), g.st(p, s0+300, kPub2, nil, keys(kPub1)))

	g.scenario("equal seq", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	e := g.delegated(p, kPub1, g.deleg(kRoot1, kPub1))
	g.accept("first fetch", t0, e, g.st(p, s0, kPub1, nil, nil))
	g.accept("the same list fetched again", t0.Add(h), e, g.st(p, s0, kPub1, nil, nil))
	p = listPayload(t, testListID, s0, t0.Add(-time.Second), nil, nil)
	g.reject("equal seq with a different payload", t0.Add(h), g.delegated(p, kPub1, g.deleg(kRoot1, kPub1)))

	g.scenario("learned roots are limited to 4", roots, rec, 0)
	k := func(n string) ed25519.PrivateKey { return testKey("extra-" + n) }
	p = g.list(s0, t0, keys(k("a"), k("b"), k("c")), nil)
	g.accept("three learned roots", t0, g.signed(p, kRoot1), g.st(p, s0, kRoot1, keys(k("a"), k("b"), k("c")), nil))
	p = g.list(s0+1, t0.Add(time.Second), keys(k("d"), k("e")), nil)
	g.reject("two more would make five", t0, g.signed(p, kRoot1))
	p = g.list(s0+2, t0.Add(2*time.Second), keys(k("e")), keys(k("a")))
	g.accept("recovery revokes one and adds one: still four", t0, g.signed(p, kRecovery), g.st(p, s0+2, kRecovery, keys(k("b"), k("c"), k("e")), keys(k("a"))))

	g.scenario("signatures", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	g.accept("an unknown key's signature first, then the root's", t0, g.signed(p, kStranger, kRoot1), g.st(p, s0, kRoot1, nil, nil))
	p = g.list(s0+1, t0.Add(time.Second), nil, nil)
	tampered := g.signed(p, kRoot1)
	q := append([]byte(nil), p...)
	q[bytes.Index(q, []byte("US West"))] = 'V'
	tampered.Payload = b64.EncodeToString(q)
	g.reject("one payload byte changed", t0, tampered)
	g.reject("signed by an unknown key only", t0, g.signed(p, kStranger))
	g.reject("a list payload signed as an invite", t0, mustSign(t, KindInvite, p, kRoot1))
	p = listPayload(t, "lst_0000000000000002", s0+2, t0, nil, nil)
	g.reject("another list_id", t0, g.signed(p, kRoot1))
	p = listPayload(t, testListID, t0.Add(-40*day).Unix(), t0.Add(-40*day), nil, nil)
	g.reject("an expired list with a lower seq is still a rollback", t0, g.signed(p, kRoot1))

	g.scenario("an expired list is accepted (the client shows it as stale)", roots, rec, 0)
	p = listPayload(t, testListID, t0.Add(-40*day).Unix(), t0.Add(-40*day), nil, nil)
	g.accept("expires_at ten days ago", t0, g.signed(p, kRoot1), g.st(p, t0.Add(-40*day).Unix(), kRoot1, nil, nil))

	g.scenario("planned root rotation", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), nil)
	g.accept("root1 and root2 sign a list adding root2", t0, g.signed(p, kRoot2, kRoot1), g.st(p, s0, kRoot1, keys(kRoot2), nil))
	p = g.list(s0+1, t0.Add(time.Second), nil, nil)
	g.accept("a publishing key delegated by root2", t0, g.delegated(p, kPub2, g.deleg(kRoot2, kPub2)), g.st(p, s0+1, kPub2, keys(kRoot2), nil))

	g.scenario("shipped root cannot revoke a learned root", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), nil)
	g.accept("recovery adds root2", t0, g.signed(p, kRecovery), g.st(p, s0, kRecovery, keys(kRoot2), nil))
	p = g.list(s0+1, t0.Add(time.Second), nil, keys(kRoot2))
	g.reject("shipped root1 revokes learned root2", t0, g.signed(p, kRoot1))

	g.scenario("the strongest signer decides", roots, rec, 0)
	p = g.list(s0, t0, keys(kRoot2), keys(kRoot1))
	g.accept("root1 and the recovery key sign a list revoking root1: the recovery key decides", t0, g.signed(p, kRoot1, kRecovery), g.st(p, s0, kRecovery, keys(kRoot2), keys(kRoot1)))

	// A client of an old zip never fetches the recovery list that taught
	// other clients root2; a delegation that the recovery key co-signs is
	// what it can follow.
	g.scenario("recovery-co-signed delegation for clients that never learned the new root", roots, rec, 0)
	p = g.list(s0, t0, nil, nil)
	both := mustSign(t, KindDelegation, mustJSON(t, Delegation{V: 1, ListID: testListID, Key: keyText(kPub2),
		IssuedAt: t0.Add(-day), ExpiresAt: t0.Add(100 * day), Scope: []string{ScopeList}}), kRoot2, kRecovery)
	g.accept("delegation signed by root2 (unknown here) and the recovery key", t0, g.delegated(p, kPub2, &both), g.st(p, s0, kPub2, nil, nil))
	p = g.list(s0+1, t0.Add(time.Second), nil, nil)
	g.reject("a delegation by root2 alone", t0.Add(time.Second), g.delegated(p, kPub2, delegationEnv(t, kRoot2, kPub2, testListID, t0.Add(-day), t0.Add(100*day), ScopeList)))

	return trustFile{
		Comment: "VerifyList scenarios (nakama/hostproto). For each scenario: build TrustAnchors from anchors, start from state, " +
			"and for each step call VerifyList(envelope, anchors, state, now); the result must be accepted iff accept, " +
			"and the state afterwards (unchanged on a reject) must equal the step's state. Generated by trust_test.go (-update).",
		Scenarios: g.scenarios,
	}
}

func TestTrustFile(t *testing.T) {
	f := buildTrustFile(t)
	data, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	writeOrCompare(t, "trust.json", append(data, '\n'))
}

func TestTrustScenarios(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f trustFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Scenarios) < 15 {
		t.Fatalf("only %d scenarios", len(f.Scenarios))
	}
	for _, sc := range f.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			a := sc.Anchors.anchors(t)
			st := sc.State
			for i, step := range sc.Steps {
				before := cloneState(st)
				_, next, err := VerifyList(step.Envelope, a, st, step.Now)
				if !reflect.DeepEqual(st, before) {
					t.Fatalf("step %d (%s): VerifyList changed its input state", i+1, step.Note)
				}
				if step.Accept != (err == nil) {
					t.Fatalf("step %d (%s): accept=%v, err=%v", i+1, step.Note, step.Accept, err)
				}
				if err != nil {
					if !errors.Is(err, ErrRejected) {
						t.Fatalf("step %d (%s): error does not wrap ErrRejected: %v", i+1, step.Note, err)
					}
					if !reflect.DeepEqual(next, st) {
						t.Fatalf("step %d (%s): a reject returned a changed state", i+1, step.Note)
					}
				} else {
					st = next
					// The engine's cache load must take what VerifyList took.
					if _, err := VerifyCached(step.Envelope, a, st); err != nil {
						t.Fatalf("step %d (%s): VerifyCached refused the accepted list: %v", i+1, step.Note, err)
					}
				}
				if !reflect.DeepEqual(st, step.State) {
					t.Fatalf("step %d (%s): state\n got %+v\nwant %+v", i+1, step.Note, st, step.State)
				}
			}
		})
	}
}

func cloneState(s TrustState) TrustState {
	s.LearnedRoots = slices.Clone(s.LearnedRoots)
	s.Revoked = slices.Clone(s.Revoked)
	return s
}

func TestVerifyCached(t *testing.T) {
	a := TrustAnchors{Roots: []ed25519.PublicKey{pubOf(kRoot1)}, Recovery: []ed25519.PublicKey{pubOf(kRecovery)}, ListID: testListID}
	p := listPayload(t, testListID, s0, t0, nil, nil)
	deleg := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(30*day), ScopeList)
	e := mustSign(t, KindServerList, p, kPub1)
	e.Delegation = deleg
	_, st, err := VerifyList(e, a, TrustState{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCached(e, a, st); err != nil {
		t.Fatalf("cached list refused: %v", err)
	}
	// The delegation is judged at the list's issued_at, so a cached list
	// outlives its delegation (until the client hides it as stale).
	other := mustSign(t, KindServerList, listPayload(t, testListID, s0+1, t0, nil, nil), kPub1)
	other.Delegation = deleg
	if _, err := VerifyCached(other, a, st); err == nil {
		t.Fatal("a list other than the accepted one was taken")
	}
	revoked := st
	revoked.Revoked = []string{keyText(kPub1)}
	if _, err := VerifyCached(e, a, revoked); err == nil {
		t.Fatal("a cached list by a revoked key was taken")
	}
	otherSeq := st
	otherSeq.Seq++
	if _, err := VerifyCached(e, a, otherSeq); err == nil {
		t.Fatal("a cached list whose seq differs from the trust state was taken")
	}
	// A new zip whose snapshot is newer than the cached list (min_seq
	// above the cached seq): the cache is not used.
	newer := a
	newer.MinSeq = s0 + 1
	if _, err := VerifyCached(e, newer, st); !errors.Is(err, ErrRejected) {
		t.Fatalf("a cached list below min_seq was taken: %v", err)
	}
	newer.MinSeq = s0
	if _, err := VerifyCached(e, newer, st); err != nil {
		t.Fatalf("a cached list at min_seq refused: %v", err)
	}
	b := a
	b.ListID = "lst_0000000000000009"
	if _, err := VerifyCached(e, b, st); err == nil {
		t.Fatal("a cached list of another list_id was taken")
	}
}

func TestTrustedRootsAndDisabled(t *testing.T) {
	a := TrustAnchors{Roots: []ed25519.PublicKey{pubOf(kRoot1), pubOf(kRoot2)}, ListID: testListID}
	st := TrustState{LearnedRoots: keys(kRoot3, kRoot2), Revoked: keys(kRoot1)}
	got := a.TrustedRoots(st)
	if len(got) != 2 || !got[0].Equal(pubOf(kRoot2)) || !got[1].Equal(pubOf(kRoot3)) {
		t.Fatalf("TrustedRoots = %v", got)
	}
	if a.Disabled(st) {
		t.Fatal("disabled with trusted roots")
	}
	st.Revoked = keys(kRoot1, kRoot2, kRoot3)
	if !a.Disabled(st) {
		t.Fatal("not disabled with every root revoked and no recovery key")
	}
	a.Recovery = []ed25519.PublicKey{pubOf(kRecovery)}
	if a.Disabled(st) {
		t.Fatal("disabled although a recovery key remains")
	}
}

func TestVerifyListBadState(t *testing.T) {
	a := TrustAnchors{Roots: []ed25519.PublicKey{pubOf(kRoot1)}, ListID: testListID}
	e := mustSign(t, KindServerList, listPayload(t, testListID, s0, t0, nil, nil), kRoot1)
	if _, _, err := VerifyList(e, a, TrustState{Revoked: []string{"ed25519:nope"}}, t0); !errors.Is(err, ErrRejected) {
		t.Fatalf("corrupt state accepted: %v", err)
	}
}
