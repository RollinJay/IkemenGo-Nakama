package hostproto

import (
	"bytes"
	"compress/flate"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestPublicKeyText(t *testing.T) {
	pub := pubOf(kRoot1)
	s := FormatPublicKey(pub)
	got, err := ParsePublicKey(s)
	if err != nil || !got.Equal(pub) {
		t.Fatalf("round trip: %v", err)
	}
	for _, bad := range []string{
		"", "ed25519:", strings.TrimPrefix(s, "ed25519:"), "ED25519:" + s[8:], s + "=", s + "A",
		"ed25519:" + strings.Repeat("A", 42), "ed25519:" + strings.ReplaceAll(strings.ReplaceAll(s[8:], "-", "+"), "_", "/"),
	} {
		if bad == s {
			continue
		}
		if _, err := ParsePublicKey(bad); err == nil {
			t.Errorf("ParsePublicKey(%q) accepted", bad)
		}
	}
	if _, err := ParsePublicKeys([]string{s, s}); err == nil {
		t.Error("duplicate keys accepted")
	}
	if len(KeyID(pub)) != 16 {
		t.Error("KeyID is not 16 characters")
	}
	if !regexp.MustCompile(`^[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}$`).MatchString(Fingerprint(pub)) {
		t.Errorf("fingerprint %q has the wrong form", Fingerprint(pub))
	}
}

func TestFingerprintPrefix(t *testing.T) {
	pub := pubOf(kRoot1)
	fp := Fingerprint(pub) // XXXX-XXXX-XXXX-XXXX
	plain := strings.ReplaceAll(fp, "-", "")
	other := []byte(plain[:12])
	if other[11] == 'A' {
		other[11] = 'B'
	} else {
		other[11] = 'A'
	}
	for _, c := range []struct {
		typed string
		ok    bool
	}{
		{fp[:14], true},
		{plain[:12], true},
		{strings.ToLower(fp[:14]), true},
		{" " + plain[:4] + " " + plain[4:8] + "-" + strings.ToLower(plain[8:12]) + " ", true},
		{fp, true},
		{plain[:13], true},
		{plain[:11], false},
		{fp[:13], false}, // 11 characters and two dashes
		{string(other), false},
		{plain + "A", false},
		{"", false},
	} {
		if got := FingerprintPrefixMatches(pub, c.typed); got != c.ok {
			t.Errorf("FingerprintPrefixMatches(%q) = %v, want %v", c.typed, got, c.ok)
		}
	}
	if !FingerprintEquals(pub, strings.ToLower(fp)) || FingerprintEquals(pub, fp[:14]) {
		t.Error("FingerprintEquals")
	}
}

func TestSignErrors(t *testing.T) {
	p := []byte(`{"v":1}`)
	for name, f := range map[string]func() error{
		"unknown kind": func() error { _, err := Sign("other", p, kRoot1); return err },
		"no keys":      func() error { _, err := Sign(KindReply, p); return err },
		"five keys": func() error {
			_, err := Sign(KindServerList, p, kRoot1, kRoot2, kRoot3, kPub1, kPub2)
			return err
		},
		"same key twice": func() error { _, err := Sign(KindServerList, p, kRoot1, kRoot1); return err },
		"not JSON":       func() error { _, err := Sign(KindReply, []byte("{"), kRoot1); return err },
		"short key":      func() error { _, err := Sign(KindReply, p, kRoot1[:10]); return err },
	} {
		if err := f(); !errors.Is(err, ErrBadEnvelope) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerify(t *testing.T) {
	p := []byte(`{"v":1,"x":"payload"}`)
	all := []ed25519.PrivateKey{kRoot1, kRoot2, kRecovery}
	e := mustSign(t, KindServerList, p, all...)
	for _, k := range all {
		got, signer, err := e.Verify(KindServerList, []ed25519.PublicKey{pubOf(kStranger), pubOf(k)})
		if err != nil || !signer.Equal(pubOf(k)) || !bytes.Equal(got, p) {
			t.Fatalf("multi-signed envelope with trusted %s: %v", keyText(k), err)
		}
	}
	if _, _, err := e.Verify(KindServerList, []ed25519.PublicKey{pubOf(kStranger)}); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("untrusted signer: %v", err)
	}
	if _, _, err := e.Verify(KindInvite, []ed25519.PublicKey{pubOf(kRoot1)}); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("wrong kind: %v", err)
	}
	// The kind is inside the signed message: relabelling fails too.
	relabelled := e
	relabelled.Format = KindInvite
	if _, _, err := relabelled.Verify(KindInvite, []ed25519.PublicKey{pubOf(kRoot1)}); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("relabelled kind: %v", err)
	}
	for i := range p {
		q := append([]byte(nil), p...)
		q[i] ^= 0x20
		if !json.Valid(q) {
			continue
		}
		tampered := e
		tampered.Payload = b64.EncodeToString(q)
		if _, _, err := tampered.Verify(KindServerList, []ed25519.PublicKey{pubOf(kRoot1)}); err == nil {
			t.Fatalf("tampered byte %d accepted", i)
		}
	}
	self := mustSign(t, KindReply, p, kRoot1)
	if _, signer, err := self.VerifySelf(KindReply); err != nil || !signer.Equal(pubOf(kRoot1)) {
		t.Fatalf("VerifySelf: %v", err)
	}
	two := mustSign(t, KindReply, p, kRoot1, kRoot2)
	if _, _, err := two.VerifySelf(KindReply); !errors.Is(err, ErrBadEnvelope) {
		t.Fatalf("two signatures self-signed: %v", err)
	}
	bad := self
	bad.Sigs = []Signature{{Key: keyText(kRoot2), Sig: self.Sigs[0].Sig}}
	if _, _, err := bad.VerifySelf(KindReply); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("someone else's signature: %v", err)
	}
}

func TestUnmarshalEnvelope(t *testing.T) {
	e := mustSign(t, KindServerList, []byte(`{"v":1}`), kRoot1)
	d := mustSign(t, KindDelegation, []byte(`{"v":1}`), kRoot1)
	good := MarshalEnvelope(e)
	if !bytes.HasSuffix(good, []byte("\n")) {
		t.Fatal("MarshalEnvelope has no newline")
	}
	if _, err := UnmarshalEnvelope(good); err != nil {
		t.Fatal(err)
	}
	withDeleg := e
	withDeleg.Delegation = &d
	if _, err := UnmarshalEnvelope(MarshalEnvelope(withDeleg)); err != nil {
		t.Fatalf("list with delegation: %v", err)
	}
	nested := d
	nested.Delegation = &d
	deep := e
	deep.Delegation = &nested
	replyDeleg := mustSign(t, KindReply, []byte(`{"v":1}`), kRoot1)
	replyDeleg.Delegation = &d
	wrongDeleg := e
	wrongDeleg.Delegation = &e
	big := append(bytes.Repeat([]byte(" "), MaxEnvelopeBytes), good...)
	for name, b := range map[string][]byte{
		"too big":              big,
		"unknown format":       []byte(strings.Replace(string(good), "server-list", "server-lists", 1)),
		"no signatures":        []byte(`{"format":"ikemen-host/reply/v1","payload":"e30","sigs":[]}`),
		"payload not base64":   []byte(`{"format":"ikemen-host/reply/v1","payload":"e30=","sigs":[{"k":"` + keyText(kRoot1) + `","s":"` + e.Sigs[0].Sig + `"}]}`),
		"payload not JSON":     []byte(`{"format":"ikemen-host/reply/v1","payload":"e3","sigs":[{"k":"` + keyText(kRoot1) + `","s":"` + e.Sigs[0].Sig + `"}]}`),
		"short signature":      []byte(`{"format":"ikemen-host/reply/v1","payload":"e30","sigs":[{"k":"` + keyText(kRoot1) + `","s":"AAAA"}]}`),
		"bad key":              []byte(`{"format":"ikemen-host/reply/v1","payload":"e30","sigs":[{"k":"ed25519:x","s":"` + e.Sigs[0].Sig + `"}]}`),
		"nested delegation":    MarshalEnvelope(deep),
		"delegation on reply":  MarshalEnvelope(replyDeleg),
		"delegation not deleg": MarshalEnvelope(wrongDeleg),
		"not JSON":             []byte("nope"),
	} {
		if _, err := UnmarshalEnvelope(b); !errors.Is(err, ErrBadEnvelope) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dup := e
	dup.Sigs = append(dup.Sigs, dup.Sigs[0])
	if _, err := UnmarshalEnvelope(MarshalEnvelope(dup)); !errors.Is(err, ErrBadEnvelope) {
		t.Errorf("duplicate signer: %v", err)
	}
}

func TestCodes(t *testing.T) {
	reply := mustSign(t, KindReply, []byte(`{"v":1,"operator":"Alex"}`), kRoot1)
	code, err := EncodeCode(reply)
	if err != nil || !strings.HasPrefix(code, PrefixReply) {
		t.Fatalf("EncodeCode: %q, %v", code, err)
	}
	// Chat apps wrap lines and people paste "<code>".
	var wrapped strings.Builder
	for i := 0; i < len(code); i += 20 {
		wrapped.WriteString(code[i:min(i+20, len(code))])
		wrapped.WriteString("\r\n ")
	}
	for _, s := range []string{code, "<" + code + ">", "\n\t" + wrapped.String(), " <" + wrapped.String() + "> "} {
		e, err := DecodeCode(s)
		if err != nil || e.Payload != reply.Payload {
			t.Fatalf("DecodeCode(%q): %v", s, err)
		}
	}
	if _, err := EncodeCode(mustSign(t, KindServerList, []byte(`{}`), kRoot1)); !errors.Is(err, ErrBadEnvelope) {
		t.Fatalf("a list got a code: %v", err)
	}
	if _, err := DecodeCode(PrefixInvite + strings.TrimPrefix(code, PrefixReply)); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("invite prefix on a reply: %v", err)
	}
	for _, s := range []string{"", "IKH1-XXX-abc", PrefixReply + "!!!", PrefixReply + "AAAA", strings.Repeat("A", maxCodeChars+1)} {
		if _, err := DecodeCode(s); err == nil {
			t.Errorf("DecodeCode(%q) accepted", s[:min(len(s), 20)])
		}
	}
	// A deflate bomb stops at the inflated size limit.
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	w.Write([]byte(`{"format":"ikemen-host/reply/v1","payload":"` + strings.Repeat("A", 4<<20) + `"}`))
	w.Close()
	if _, err := DecodeCode(PrefixReply + b64.EncodeToString(buf.Bytes())); !errors.Is(err, ErrBadEnvelope) || !strings.Contains(err.Error(), "inflates") {
		t.Fatalf("deflate bomb: %v", err)
	}
}

// inviteEnv makes an invite envelope; mod may change the invite first.
func inviteEnv(t *testing.T, mod func(*Invite), signer ed25519.PrivateKey, deleg *Envelope) Envelope {
	raw := exampleSettingsRaw(t)
	inv := Invite{
		V: 1, InviteID: "inv_0123456789abcdef", ListID: testListID, IssuedAt: t0, ExpiresAt: t0.Add(14 * day),
		CreatorName: "Example Creator", CreatorKeys: keys(kRoot1), RecoveryKeys: keys(kRecovery),
		ListURLs: []string{"https://creator.example.org/.well-known/ikemen/servers.json"},
		Region:   InviteRegion{ID: "sa", Label: "South America", Locked: true},
		Settings: raw, SettingsDigest: SettingsDigest(raw),
	}
	if mod != nil {
		mod(&inv)
	}
	e := mustSign(t, KindInvite, mustJSON(t, inv), signer)
	e.Delegation = deleg
	return e
}

func TestOpenInvite(t *testing.T) {
	typed := Fingerprint(pubOf(kRoot1))[:14]
	now := t0.Add(time.Hour)
	deleg := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeList, ScopeInvite)
	listOnly := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeList)
	strangerDeleg := delegationEnv(t, kStranger, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeInvite)

	inv, a, err := OpenInvite(inviteEnv(t, nil, kPub1, deleg), typed, now)
	if err != nil {
		t.Fatal(err)
	}
	if inv.InviteID != "inv_0123456789abcdef" || a.ListID != testListID || len(a.Roots) != 1 || len(a.Recovery) != 1 || a.MinSeq != 0 {
		t.Fatalf("invite %+v anchors %+v", inv, a)
	}
	for _, typed := range []string{strings.ToLower(strings.ReplaceAll(typed, "-", "")), Fingerprint(pubOf(kRoot1))} {
		if _, _, err := OpenInvite(inviteEnv(t, nil, kRoot1, nil), typed, now); err != nil {
			t.Fatalf("root-signed invite with %q: %v", typed, err)
		}
	}
	if _, _, err := OpenInvite(inviteEnv(t, nil, kRecovery, nil), typed, now); err != nil {
		t.Fatalf("recovery-signed invite: %v", err)
	}

	// The typed prefix is checked before anything else: a broken
	// signature and an expired invite still say "wrong fingerprint".
	broken := inviteEnv(t, func(i *Invite) { i.ExpiresAt = t0.Add(-time.Hour); i.IssuedAt = t0.Add(-day) }, kStranger, nil)
	wrong := Fingerprint(pubOf(kRoot2))[:14]
	for _, c := range []struct {
		name  string
		typed string
	}{{"wrong prefix", wrong}, {"11 characters", typed[:13]}, {"empty", ""}} {
		if _, _, err := OpenInvite(broken, c.typed, now); !errors.Is(err, ErrFingerprint) {
			t.Errorf("%s: %v", c.name, err)
		}
		if _, _, err := OpenInvite(inviteEnv(t, nil, kRoot1, nil), c.typed, now); !errors.Is(err, ErrFingerprint) {
			t.Errorf("%s on a good invite: %v", c.name, err)
		}
	}

	for _, c := range []struct {
		name string
		e    Envelope
		now  time.Time
	}{
		{"signed by a stranger", inviteEnv(t, nil, kStranger, nil), now},
		{"delegation for lists only", inviteEnv(t, nil, kPub1, listOnly), now},
		{"delegation by a stranger", inviteEnv(t, nil, kPub1, strangerDeleg), now},
		{"expired", inviteEnv(t, nil, kRoot1, nil), t0.Add(15 * day)},
		{"valid for 61 days", inviteEnv(t, func(i *Invite) { i.ExpiresAt = t0.Add(61 * day) }, kRoot1, nil), now},
		{"http list URL", inviteEnv(t, func(i *Invite) { i.ListURLs = []string{"http://creator.example.org/servers.json"} }, kRoot1, nil), now},
		{"IP list URL", inviteEnv(t, func(i *Invite) { i.ListURLs = []string{"https://203.0.113.10/servers.json"} }, kRoot1, nil), now},
		{"port 80 list URL", inviteEnv(t, func(i *Invite) { i.ListURLs = []string{"https://creator.example.org:80/servers.json"} }, kRoot1, nil), now},
		{"five list URLs", inviteEnv(t, func(i *Invite) {
			for _, h := range []string{"a", "b", "c", "d"} {
				i.ListURLs = append(i.ListURLs, "https://"+h+".example.org/servers.json")
			}
		}, kRoot1, nil), now},
		{"settings digest", inviteEnv(t, func(i *Invite) { i.SettingsDigest = "sha256:" + hex64('0') }, kRoot1, nil), now},
		{"newer version", inviteEnv(t, func(i *Invite) { i.V = 2 }, kRoot1, nil), now},
		{"a key both root and recovery", inviteEnv(t, func(i *Invite) { i.RecoveryKeys = keys(kRoot1) }, kRoot1, nil), now},
	} {
		if _, _, err := OpenInvite(c.e, typed, c.now); err == nil {
			t.Errorf("%s: accepted", c.name)
		} else if errors.Is(err, ErrFingerprint) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func exampleReply() Reply {
	raw := []byte(`{}`)
	return Reply{
		V: 1, InviteID: "inv_0123456789abcdef", ListID: testListID, SettingsDigest: SettingsDigest(raw),
		CreatedAt: t0, HostKey: keyText(testKey("host-volunteer")), Operator: "Alex", AppVersion: "1.0.0",
		Server: ReplyServer{ID: "demo-sa", Name: "Demo Fighters (South America)", Region: "sa", RegionLabel: "South America",
			Host: "volunteer.example.net", Port: 443, SSL: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"},
		Relay: true, PublishConsent: true,
	}
}

func TestReplyValidate(t *testing.T) {
	if err := exampleReply().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		mod      func(*Reply)
		reserved bool
	}{
		{"control character", func(r *Reply) { r.Operator = "Al\x07ex" }, false},
		{"newline", func(r *Reply) { r.Server.Name = "Demo\nFighters" }, false},
		{"bidi override", func(r *Reply) { r.Server.Name = "Demo ‮Fighters" }, false},
		{"non-ASCII", func(r *Reply) { r.Operator = "José" }, false},
		{"zero width space", func(r *Reply) { r.Server.RegionLabel = "South​America" }, false},
		{"Official", func(r *Reply) { r.Server.Name = "Official Demo Server" }, true},
		{"admin in operator", func(r *Reply) { r.Operator = "TheAdmin" }, true},
		{"IKEMEN", func(r *Reply) { r.Server.Name = "IKEMEN Brazil" }, true},
		{"operator 33 characters", func(r *Reply) { r.Operator = strings.Repeat("a", 33) }, false},
		{"name 65 characters", func(r *Reply) { r.Server.Name = strings.Repeat("a", 65) }, false},
		{"region label 33", func(r *Reply) { r.Server.RegionLabel = strings.Repeat("a", 33) }, false},
		{"empty operator", func(r *Reply) { r.Operator = "" }, false},
		{"leading space", func(r *Reply) { r.Operator = " Alex" }, false},
		{"two spaces", func(r *Reply) { r.Server.Name = "Demo  Fighters" }, false},
		{"port 22", func(r *Reply) { r.Server.Port = 22 }, false},
		{"port 80", func(r *Reply) { r.Server.Port = 80 }, false},
		{"port 70000", func(r *Reply) { r.Server.Port = 70000 }, false},
		{"no TLS", func(r *Reply) { r.Server.SSL = false }, false},
		{"IP host", func(r *Reply) { r.Server.Host = "203.0.113.5" }, false},
		{"one-label host", func(r *Reply) { r.Server.Host = "localhost" }, false},
		{"host with underscore", func(r *Reply) { r.Server.Host = "a_b.example.org" }, false},
		{"server id upper case", func(r *Reply) { r.Server.ID = "Demo-sa" }, false},
		{"region too long", func(r *Reply) { r.Server.Region = strings.Repeat("a", 17) }, false},
		{"short server key", func(r *Reply) { r.Server.ServerKey = "abc" }, false},
		{"server key with a quote", func(r *Reply) { r.Server.ServerKey = "4f1e8c2a9b7d3e6f'a1c5b8d" }, false},
		{"no consent", func(r *Reply) { r.PublishConsent = false }, false},
		{"bad host key", func(r *Reply) { r.HostKey = "ed25519:abc" }, false},
		{"bad digest", func(r *Reply) { r.SettingsDigest = "sha256:abc" }, false},
		{"newer version", func(r *Reply) { r.V = 2 }, false},
	} {
		r := exampleReply()
		c.mod(&r)
		err := r.Validate()
		if err == nil {
			t.Errorf("%s: accepted", c.name)
		} else if errors.Is(err, ErrReservedName) != c.reserved {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	r := exampleReply()
	r.Server.Port = 8443
	if err := r.Validate(); err != nil || !UnusualPort(r.Server.Port) {
		t.Errorf("port 8443: %v", err)
	}
	r = exampleReply()
	r.Operator = "Example Creator fan"
	if err := r.Validate(); err != nil {
		t.Errorf("creator name without the creator check: %v", err)
	}
	if err := r.CheckNames("example creator"); !errors.Is(err, ErrReservedName) {
		t.Errorf("creator name: %v", err)
	}
}

func TestOpenReply(t *testing.T) {
	host := testKey("host-volunteer")
	r := exampleReply()
	got, err := OpenReply(mustSign(t, KindReply, mustJSON(t, r), host))
	if err != nil || got.Operator != "Alex" {
		t.Fatalf("OpenReply: %v", err)
	}
	if _, err := OpenReply(mustSign(t, KindReply, mustJSON(t, r), kStranger)); !errors.Is(err, ErrNotSelfSigned) {
		t.Fatalf("signed by another key: %v", err)
	}
	r.Server.Name = "Official Demo"
	got, err = OpenReply(mustSign(t, KindReply, mustJSON(t, r), host))
	if !errors.Is(err, ErrReservedName) || got.Server.Name != "Official Demo" {
		t.Fatalf("reserved name: %+v, %v", got, err)
	}
	r.Server.Port = 22
	if got, err := OpenReply(mustSign(t, KindReply, mustJSON(t, r), host)); err == nil || got.Server.ID != "" {
		t.Fatalf("a bad reply came back: %v", err)
	}
}

func TestSettingsValidate(t *testing.T) {
	if err := exampleSettings().Validate(); err != nil {
		t.Fatal(err)
	}
	ok := []func(*GameSettings){
		func(s *GameSettings) { s.Ranking, s.RankedRules = nil, json.RawMessage("null") },
		func(s *GameSettings) { s.RankedEnv, s.StunServers = nil, nil },
		func(s *GameSettings) {
			s.Modules.URL = "https://creator.example.org:8443/m.tar.gz"
			s.Modules.Release = ""
		},
		func(s *GameSettings) { s.StunServers = []string{"203.0.113.7:3478", "[2001:db8::1]:3478"} },
		func(s *GameSettings) {
			s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "365", "IKEMEN_RANKED_REPLAY_MAX_BYTES": "67108864", "IKEMEN_RANKED_CLAIM_MINUTES": "1440"}
		},
	}
	for i, mod := range ok {
		s := exampleSettings()
		mod(&s)
		if err := s.Validate(); err != nil {
			t.Errorf("ok case %d: %v", i, err)
		}
	}
	for name, mod := range map[string]func(*GameSettings){
		"relay secret in ranked_env": func(s *GameSettings) { s.RankedEnv = map[string]string{"IKEMEN_UDP_RELAY_SECRET": "123"} },
		"ranked_env not digits":      func(s *GameSettings) { s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "30 "} },
		"ranked_env empty value":     func(s *GameSettings) { s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": ""} },
		"ranked_env 11 digits": func(s *GameSettings) {
			s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_MAX_BYTES": "12345678901"}
		},
		// creator-vs-host-4: ranked_env follows the creator onto volunteers' servers, bounded.
		"replays kept forever": func(s *GameSettings) {
			s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "9999999999"}
		},
		"replays of 10 GB": func(s *GameSettings) {
			s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_MAX_BYTES": "9999999999"}
		},
		"replays 366 days":      func(s *GameSettings) { s.RankedEnv = map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "366"} },
		"claims after a day":    func(s *GameSettings) { s.RankedEnv = map[string]string{"IKEMEN_RANKED_CLAIM_MINUTES": "1441"} },
		"ranking an array":      func(s *GameSettings) { s.Ranking = json.RawMessage(`[1]`) },
		"ranking a string":      func(s *GameSettings) { s.Ranking = json.RawMessage(`"x"`) },
		"ranked_rules bad JSON": func(s *GameSettings) { s.RankedRules = json.RawMessage(`{"a":}`) },
		"game id":               func(s *GameSettings) { s.Game = "Demo" },
		"build":                 func(s *GameSettings) { s.Build = "Demo Online" },
		"title 49":              func(s *GameSettings) { s.Title = strings.Repeat("a", 49) },
		"title control":         func(s *GameSettings) { s.Title = "Demo\x00" },
		"creator name":          func(s *GameSettings) { s.CreatorName = "" },
		"nakama version":        func(s *GameSettings) { s.NakamaVersion = "3.41" },
		"modules digest":        func(s *GameSettings) { s.Modules.Digest = hex64('1') },
		"modules sha":           func(s *GameSettings) { s.Modules.SHA256 = "sha256:" + hex64('1') },
		"modules http":          func(s *GameSettings) { s.Modules.URL = "http://creator.example.org/m.tar.gz" },
		"modules IP":            func(s *GameSettings) { s.Modules.URL = "https://10.0.0.1/m.tar.gz" },
		"modules IPv6":          func(s *GameSettings) { s.Modules.URL = "https://[::1]/m.tar.gz" },
		"modules port 22":       func(s *GameSettings) { s.Modules.URL = "https://creator.example.org:22/m.tar.gz" },
		"modules user info":     func(s *GameSettings) { s.Modules.URL = "https://u:p@creator.example.org/m.tar.gz" },
		"modules fragment":      func(s *GameSettings) { s.Modules.URL = "https://creator.example.org/m.tar.gz#x" },
		"release":               func(s *GameSettings) { s.Modules.Release = "v1 beta" },
		"stun no port":          func(s *GameSettings) { s.StunServers = []string{"stun.example.org"} },
		"stun port 0":           func(s *GameSettings) { s.StunServers = []string{"stun.example.org:0"} },
		"stun bad host":         func(s *GameSettings) { s.StunServers = []string{"stun example:3478"} },
		"nine stun servers": func(s *GameSettings) {
			s.StunServers = strings.Split(strings.Repeat("s.example.org:1,", 9)[:9*16-1], ",")
		},
		"newer version": func(s *GameSettings) { s.V = 2 },
		"no version":    func(s *GameSettings) { s.V = 0 },
	} {
		s := exampleSettings()
		mod(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCompactSettings(t *testing.T) {
	s := exampleSettings()
	raw, err := CompactSettings(s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("\n")) || bytes.Contains(raw, []byte(": ")) {
		t.Fatalf("not compact: %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"ranking":{"default":{"preset":"elo_upset_rule","levels":`)) {
		t.Fatalf("ranking not compacted in place: %s", raw)
	}
	got, err := ParseSettings(raw)
	if err != nil || got.Game != "demo" || got.RankedEnv["IKEMEN_RANKED_CLAIM_MINUTES"] != "15" {
		t.Fatalf("ParseSettings: %v", err)
	}
	s.Ranking, s.RankedRules = nil, json.RawMessage("  ")
	raw, err = CompactSettings(s)
	if err != nil || !bytes.Contains(raw, []byte(`"ranking":null,"ranked_rules":null`)) {
		t.Fatalf("empty ranking: %s, %v", raw, err)
	}
	s.Ranking = json.RawMessage("{")
	if _, err := CompactSettings(s); err == nil {
		t.Fatal("bad ranking JSON compacted")
	}
	if d := SettingsDigest([]byte("{}")); d != "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a" {
		t.Fatalf("SettingsDigest = %s", d)
	}
}

func TestServerListValidate(t *testing.T) {
	base := func() ServerList {
		var l ServerList
		if err := json.Unmarshal(listPayload(t, testListID, s0, t0, nil, nil), &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	if err := base().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*ServerList){
		"duplicate id":        func(l *ServerList) { l.Servers = append(l.Servers, l.Servers[0]) },
		"duplicate host:port": func(l *ServerList) { e := l.Servers[0]; e.ID = "other"; l.Servers = append(l.Servers, e) },
		"default not listed":  func(l *ServerList) { l.DefaultServer = "nope" },
		"status":              func(l *ServerList) { l.Servers[0].Status = "removed" },
		"no servers":          func(l *ServerList) { l.Servers = nil },
		"nine mirrors": func(l *ServerList) {
			l.Mirrors = nil
			for i := range 9 {
				l.Mirrors = append(l.Mirrors, "https://m"+string(rune('a'+i))+".example.org/servers.json")
			}
		},
		"game differs":         func(l *ServerList) { l.Game = "other" },
		"digest differs":       func(l *ServerList) { l.SettingsDigest = "sha256:" + hex64('0') },
		"lifetime 91 days":     func(l *ServerList) { l.ExpiresAt = l.IssuedAt.Add(91 * day) },
		"expires before":       func(l *ServerList) { l.ExpiresAt = l.IssuedAt },
		"seq 0":                func(l *ServerList) { l.Seq = 0 },
		"next and revoked":     func(l *ServerList) { l.Keys = ListKeys{Next: keys(kRoot2), Revoked: keys(kRoot2)} },
		"five next keys":       func(l *ServerList) { l.Keys.Next = keys(kRoot1, kRoot2, kRoot3, kPub1, kPub2) },
		"entry name bidi":      func(l *ServerList) { l.Servers[0].Name = "Demo ‮" },
		"entry key with space": func(l *ServerList) { l.Servers[0].ServerKey = "a b" },
		"entry no TLS":         func(l *ServerList) { l.Servers[0].SSL = false },
		"entry host key":       func(l *ServerList) { l.Servers[0].HostKey = "x" },
		"entry added_at":       func(l *ServerList) { l.Servers[0].AddedAt = time.Time{} },
	} {
		l := base()
		mod(&l)
		if err := l.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	b, _ := json.Marshal(ListKeys{})
	if string(b) != `{"next":[],"revoked":[]}` {
		t.Errorf("empty ListKeys = %s", b)
	}
}

func TestServerInfo(t *testing.T) {
	host := testKey("host-volunteer")
	x := ServerInfo{
		V: 1, ServerID: "demo-sa", Host: "volunteer.example.net", Game: "demo", Build: "DemoOnline1", Region: "sa",
		SettingsDigest: "sha256:" + hex64('1'), ModulesDigest: "sha256:" + hex64('2'), NakamaVersion: "3.41.0",
		ListID: testListID, SignedAt: t0,
	}
	p := mustJSON(t, x)
	if bytes.Contains(p, []byte("creator_seen_at")) {
		t.Errorf("zero creator_seen_at written: %s", p)
	}
	if _, err := OpenServerInfo(mustSign(t, KindServerInfo, p, host), pubOf(host)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenServerInfo(mustSign(t, KindServerInfo, p, host), pubOf(kStranger)); !errors.Is(err, ErrNotSelfSigned) {
		t.Fatalf("another host key: %v", err)
	}
	x.ModulesDigest = ""
	if _, err := OpenServerInfo(mustSign(t, KindServerInfo, mustJSON(t, x), host), pubOf(host)); err == nil {
		t.Fatal("info without modules digest accepted")
	}
	if _, err := OpenServerInfo(mustSign(t, KindReply, p, host), pubOf(host)); !errors.Is(err, ErrWrongKind) {
		t.Fatalf("reply as info: %v", err)
	}
}

func TestReleaseSums(t *testing.T) {
	r := ReleaseSums{V: 1, Repo: "example/ikemen-fork", Tag: "v1.0.0", Commit: hex64('c')[:40], SumsSHA256: hex64('d')}
	e := mustSign(t, KindReleaseSums, mustJSON(t, r), kRoot1)
	if _, err := OpenReleaseSums(e, []ed25519.PublicKey{pubOf(kRoot1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReleaseSums(e, []ed25519.PublicKey{pubOf(kRoot2)}); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("unknown release key: %v", err)
	}
	if _, err := OpenReleaseSums(e, nil); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("no release keys: %v", err)
	}
	r.Repo = "no-slash"
	if _, err := OpenReleaseSums(mustSign(t, KindReleaseSums, mustJSON(t, r), kRoot1), []ed25519.PublicKey{pubOf(kRoot1)}); err == nil {
		t.Fatal("bad repo accepted")
	}
}

func TestDelegation(t *testing.T) {
	roots := []ed25519.PublicKey{pubOf(kRoot1)}
	e := delegationEnv(t, kRoot1, kPub1, testListID, t0, t0.Add(120*day), ScopeList)
	d, err := OpenDelegation(*e, roots, testListID, t0)
	if err != nil || !d.Allows(ScopeList) || d.Allows(ScopeInvite) {
		t.Fatalf("OpenDelegation: %+v %v", d, err)
	}
	if _, err := OpenDelegation(*delegationEnv(t, kRoot1, kPub1, testListID, t0, t0.Add(121*day), ScopeList), roots, testListID, t0); err == nil {
		t.Fatal("121 days accepted")
	}
	if _, err := OpenDelegation(*delegationEnv(t, kRoot1, kPub1, testListID, t0, t0.Add(day), "publish"), roots, testListID, t0); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if _, err := OpenDelegation(*delegationEnv(t, kRoot1, kPub1, testListID, t0, t0.Add(day)), roots, testListID, t0); err == nil {
		t.Fatal("empty scope accepted")
	}
	if _, err := OpenDelegation(*e, roots, testListID, t0.Add(-25*time.Hour)); err == nil {
		t.Fatal("not yet valid accepted")
	}
	if _, err := OpenDelegation(*e, roots, testListID, t0.Add(-23*time.Hour)); err != nil {
		t.Fatalf("one day of grace before: %v", err)
	}
}

func TestDirectory(t *testing.T) {
	snap := mustSign(t, KindServerList, listPayload(t, testListID, s0, t0, nil, nil), kRoot1)
	d := Directory{V: 1, ListID: testListID, URLs: []string{"https://creator.example.org/.well-known/ikemen/servers.json"},
		Keys: keys(kRoot1), RecoveryKeys: keys(kRecovery), MinSeq: s0, Snapshot: &snap}
	a, err := d.Anchors()
	if err != nil || a.MinSeq != s0 || len(a.Roots) != 1 || len(a.Recovery) != 1 {
		t.Fatalf("Anchors: %+v %v", a, err)
	}
	f := ClientProfilesFile{Version: 1, Default: "demo-us-west", Servers: []ClientProfile{{ID: "demo-us-west", Host: "creator.example.org", Port: 443, SSL: true, Status: true, Game: "demo", Build: "DemoOnline1", DeviceIDScope: DeviceIDScopeInstall}}, Directory: &d}
	raw := mustJSON(t, f)
	var back ClientProfilesFile
	if err := json.Unmarshal(raw, &back); err != nil || back.Directory == nil || back.Directory.Snapshot == nil {
		t.Fatalf("servers.json round trip: %v", err)
	}
	if _, _, err := VerifyList(*back.Directory.Snapshot, a, TrustState{}, t0); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for name, mod := range map[string]func(*Directory){
		"no URL":           func(d *Directory) { d.URLs = nil },
		"no root":          func(d *Directory) { d.Keys = nil },
		"three recovery":   func(d *Directory) { d.RecoveryKeys = keys(kRecovery, kRoot2, kRoot3) },
		"root is recovery": func(d *Directory) { d.RecoveryKeys = keys(kRoot1) },
		"negative min_seq": func(d *Directory) { d.MinSeq = -1 },
		"snapshot kind":    func(d *Directory) { r := mustSign(t, KindReply, []byte(`{}`), kRoot1); d.Snapshot = &r },
		"list id":          func(d *Directory) { d.ListID = "list1" },
	} {
		dd := d
		mod(&dd)
		if err := dd.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidators(t *testing.T) {
	for _, c := range []struct {
		f    func(string) bool
		good []string
		bad  []string
	}{
		{ValidGameID, []string{"demo", "a_1", strings.Repeat("a", 32)}, []string{"", "Demo", "a-b", strings.Repeat("a", 33)}},
		{ValidBuild, []string{"DemoOnline1", "v1.2_rc-3", strings.Repeat("a", 64)}, []string{"", "a b", "a/b", strings.Repeat("a", 65)}},
		{ValidRegionID, []string{"sa", "us-west", strings.Repeat("a", 16)}, []string{"", "US", "us_west", strings.Repeat("a", 17)}},
		{ValidServerID, []string{"demo-sa", "0a", strings.Repeat("a", 32)}, []string{"", "-a", "Demo", "a_b", strings.Repeat("a", 33)}},
		{ValidHost, []string{"example.org", "a.b-c.example.net", "creator.ikemen.test", "Example.ORG", "xn--bcher-kva.example"},
			[]string{"", "localhost", "1.2.3.4", "::1", "a..b", "-a.example.org", "a-.example.org", "a.example.org.", "a.123", "a b.org",
				"a_b.example.org", strings.Repeat("a", 64) + ".org", strings.Repeat("a.", 127) + "org"}},
	} {
		for _, s := range c.good {
			if !c.f(s) {
				t.Errorf("%q refused", s)
			}
		}
		for _, s := range c.bad {
			if c.f(s) {
				t.Errorf("%q accepted", s)
			}
		}
	}
}

func TestModulesDigest(t *testing.T) {
	files := map[string]string{"main.lua": "a", "ikemen_ranking.lua": "b", "z.lua": "c", "notes.md": "x"}
	order1 := []string{"main.lua", "ikemen_ranking.lua", "z.lua", "notes.md"}
	order2 := []string{"notes.md", "z.lua", "main.lua", "ikemen_ranking.lua"}
	digest := func(order []string) string {
		dir := t.TempDir()
		for _, name := range order {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		d, err := ModulesDigest(os.DirFS(dir))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d1, d2 := digest(order1), digest(order2)
	if d1 != d2 || !digestRe.MatchString(d1) {
		t.Fatalf("digests %s and %s", d1, d2)
	}
	mapfs := fstest.MapFS{}
	for n, c := range files {
		mapfs[n] = &fstest.MapFile{Data: []byte(c)}
	}
	if d, _ := ModulesDigest(mapfs); d != d1 {
		t.Fatal("MapFS digest differs from DirFS")
	}
	mapfs["notes.md"] = &fstest.MapFile{Data: []byte("changed")}
	if d, _ := ModulesDigest(mapfs); d != d1 {
		t.Fatal("a non-.lua file changed the digest")
	}
	mapfs["z.lua"] = &fstest.MapFile{Data: []byte("changed")}
	if d, _ := ModulesDigest(mapfs); d == d1 {
		t.Fatal("a changed module kept the digest")
	}
	for name, fsys := range map[string]fstest.MapFS{
		"subdirectory": {"main.lua": {Data: []byte("a")}, "sub/x.lua": {Data: []byte("b")}},
		"bad name":     {"main.lua": {Data: []byte("a")}, "a b.lua": {Data: []byte("b")}},
		"no modules":   {"README.md": {Data: []byte("a")}},
		"too big":      {"main.lua": {Data: make([]byte, MaxModuleBytes+1)}},
	} {
		if _, err := ModulesDigest(fsys); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := fstest.MapFS{}
	for i := 0; i <= MaxModuleFiles; i++ {
		many[string(rune('a'+i/26))+string(rune('a'+i%26))+".lua"] = &fstest.MapFile{Data: []byte("x")}
	}
	if _, err := ModulesDigest(many); err == nil {
		t.Error("65 modules accepted")
	}
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "real.txt"), []byte("a"), 0o644)
		if err := os.Symlink("real.txt", filepath.Join(dir, "main.lua")); err != nil {
			t.Fatal(err)
		}
		if _, err := ModulesDigest(os.DirFS(dir)); err == nil {
			t.Error("a symlinked module accepted")
		}
	}
}

func TestRejectSecrets(t *testing.T) {
	secret := "0123456789abcdef/0123456789abcdef"
	secrets := []string{"", "unrelated-secret-value", secret}
	for name, raw := range map[string]string{
		"plain text":   "token=" + secret,
		"JSON string":  `{"a":"` + secret + `"}`,
		"JSON escaped": `{"a":"0123456789abcdef\/0123456789abcdef"}`,
		"JSON unicode": `{"x":["0123456789abcdef/0123456789abcdef"]}`,
		"JSON key":     `{"0123456789abcdef\/0123456789abcdef":1}`,
	} {
		err := RejectSecrets([]byte(raw), secrets)
		if !errors.Is(err, ErrSecretPresent) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), "0123456789") {
			t.Errorf("%s: the error shows the secret", name)
		}
	}
	if err := RejectSecrets(exampleSettingsRaw(t), secrets); err != nil {
		t.Errorf("clean settings: %v", err)
	}
	if err := RejectSecrets([]byte("anything"), []string{""}); err != nil {
		t.Errorf("empty secret matched: %v", err)
	}
}

// TestStdlibOnly: the engine imports hostproto on every platform, Android
// and iOS included, so it must depend on the standard library only.
func TestStdlibOnly(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not found")
	}
	out, err := exec.Command(gobin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, line := range strings.Fields(string(out)) {
		if line != "github.com/ikemen-engine/Ikemen-GO/nakama/hostproto" {
			t.Errorf("non-standard dependency %s", line)
		}
	}
}
