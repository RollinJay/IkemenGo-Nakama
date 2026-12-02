package hostproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fuzzSeeds are the envelopes of the testdata files, marshalled.
func fuzzSeeds(t testing.TB) (envelopes [][]byte, codes []string) {
	v := readVectors(t)
	for _, e := range v.Envelopes {
		envelopes = append(envelopes, MarshalEnvelope(e.Envelope))
		if e.Code != "" {
			codes = append(codes, e.Code)
		}
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f trustFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for _, sc := range f.Scenarios {
		for _, st := range sc.Steps {
			envelopes = append(envelopes, MarshalEnvelope(st.Envelope))
		}
	}
	return envelopes, codes
}

func FuzzDecodeCode(f *testing.F) {
	_, codes := fuzzSeeds(f)
	for _, c := range codes {
		f.Add(c)
		f.Add(c[:len(c)/2])
	}
	f.Add(PrefixInvite)
	f.Add("<" + PrefixReply + "AAAA>")
	f.Fuzz(func(t *testing.T, s string) {
		e, err := DecodeCode(s)
		if err != nil {
			return
		}
		c, err := EncodeCode(e)
		if err != nil {
			t.Fatalf("decoded envelope does not encode: %v", err)
		}
		back, err := DecodeCode(c)
		if err != nil || !reflect.DeepEqual(back, e) {
			t.Fatalf("code round trip: %v", err)
		}
	})
}

func FuzzUnmarshalEnvelope(f *testing.F) {
	envs, _ := fuzzSeeds(f)
	for _, e := range envs {
		f.Add(e)
	}
	f.Add([]byte(`{"format":"ikemen-host/reply/v1","payload":"e30","sigs":[{"k":"ed25519:","s":""}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		e, err := UnmarshalEnvelope(b)
		if err != nil {
			if len(b) > MaxEnvelopeBytes && !errors.Is(err, ErrBadEnvelope) {
				t.Fatalf("oversized input: %v", err)
			}
			return
		}
		if len(b) > MaxEnvelopeBytes {
			t.Fatal("oversized input accepted")
		}
		back, err := UnmarshalEnvelope(MarshalEnvelope(e))
		if err != nil || !reflect.DeepEqual(back, e) {
			t.Fatalf("marshal round trip: %v", err)
		}
		// Verification of any well-formed envelope must not panic.
		trusted := []ed25519.PublicKey{pubOf(kRoot1)}
		e.Verify(e.Format, trusted)
		e.VerifySelf(e.Format)
	})
}

// FuzzVerifyList feeds arbitrary envelopes to VerifyList with the anchors
// of the trust scenarios and a state that already accepted a list. It
// must not panic, must not change its input state, and an accepted list
// must be accepted again with the state it returned (the same list
// fetched twice), with that state unchanged.
func FuzzVerifyList(f *testing.F) {
	envs, _ := fuzzSeeds(f)
	for _, e := range envs {
		f.Add(e, false)
		f.Add(e, true)
	}
	a := TrustAnchors{
		Roots:    []ed25519.PublicKey{pubOf(kRoot1)},
		Recovery: []ed25519.PublicKey{pubOf(kRecovery)},
		ListID:   testListID,
	}
	p := listPayload(f, testListID, s0, t0, nil, nil)
	first := mustSign(f, KindServerList, p, kRoot1)
	_, accepted, err := VerifyList(first, a, TrustState{}, t0)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte, fresh bool) {
		e, err := UnmarshalEnvelope(b)
		if err != nil {
			return
		}
		st := accepted
		if fresh {
			st = TrustState{}
		}
		before := cloneState(st)
		l, next, err := VerifyList(e, a, st, t0)
		if !reflect.DeepEqual(st, before) {
			t.Fatal("VerifyList changed its input state")
		}
		if err != nil {
			if !errors.Is(err, ErrRejected) {
				t.Fatalf("error does not wrap ErrRejected: %v", err)
			}
			return
		}
		if l.ListID != testListID || next.Seq != l.Seq || len(next.LearnedRoots) > MaxLearnedRoots {
			t.Fatalf("accepted list %+v with state %+v", l, next)
		}
		_, again, err := VerifyList(e, a, next, t0)
		if err != nil {
			t.Fatalf("the same list was refused the second time: %v", err)
		}
		if !reflect.DeepEqual(again, next) {
			t.Fatalf("state changed on the same list: %+v -> %+v", next, again)
		}
		if _, err := VerifyCached(e, a, next); err != nil {
			t.Fatalf("VerifyCached refused an accepted list: %v", err)
		}
	})
}
