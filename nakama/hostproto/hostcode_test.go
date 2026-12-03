package hostproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

var canonicalHostCode = regexp.MustCompile(`^HOST-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)

func TestNewHostCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c := NewHostCode()
		if !canonicalHostCode.MatchString(c) {
			t.Fatalf("NewHostCode() = %q", c)
		}
		if n, err := NormalizeHostCode(c); err != nil || n != c {
			t.Fatalf("NormalizeHostCode(%q) = %q, %v", c, n, err)
		}
		if seen[c] {
			t.Fatalf("%q twice", c)
		}
		seen[c] = true
	}
}

func TestNormalizeHostCode(t *testing.T) {
	const want = "HOST-AB12-CD34-EF56"
	for _, in := range []string{
		"HOST-AB12-CD34-EF56", "host-ab12-cd34-ef56", "AB12-CD34-EF56", "ab12cd34ef56", "HOSTAB12CD34EF56",
		" host ab12 cd34 ef56 ", "Host-AB12CD34-EF56\n", "ab12-cd34-ef56\r\n", "--HOST--AB12--CD34--EF56--",
	} {
		got, err := NormalizeHostCode(in)
		if err != nil || got != want {
			t.Errorf("NormalizeHostCode(%q) = %q, %v", in, got, err)
		}
	}
	// O reads as 0, I and L as 1.
	for in, w := range map[string]string{
		"HOST-OOOO-IIII-LLLL": "HOST-0000-1111-1111",
		"oil0-oil0-oil0":      "HOST-0110-0110-0110",
	} {
		if got, err := NormalizeHostCode(in); err != nil || got != w {
			t.Errorf("NormalizeHostCode(%q) = %q, %v; want %q", in, got, err, w)
		}
	}
	for _, in := range []string{
		"", "HOST", "HOST-", "HOST-AB12-CD34", "HOST-AB12-CD34-EF5", "HOST-AB12-CD34-EF567",
		"HOST-AB12-CD34-EFU6",     // U is not Crockford base32
		"HOST-AB12-CD34-EF5!",     // punctuation
		"HOST-AB12-CD34-EF5é",     // not ASCII
		"HOST_AB12_CD34_EF56",     // underscores are not separators
		"HOSX-AB12-CD34-EF56",     // a wrong prefix is 16 characters
		strings.Repeat("A", 1000), // too long
		"IKH1-INV-AAAA",
	} {
		if got, err := NormalizeHostCode(in); !errors.Is(err, ErrBadHostCode) {
			t.Errorf("NormalizeHostCode(%q) = %q, %v; want ErrBadHostCode", in, got, err)
		}
	}
}

func FuzzNormalizeHostCode(f *testing.F) {
	for _, s := range []string{"HOST-AB12-CD34-EF56", "ab12cd34ef56", "oil0oil0oil0", "HOST", "", "HOSTHOSTHOST", "HOST-UUUU-0000-0000"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c, err := NormalizeHostCode(s)
		if err != nil {
			if !errors.Is(err, ErrBadHostCode) {
				t.Fatalf("error %v does not wrap ErrBadHostCode", err)
			}
			return
		}
		if !canonicalHostCode.MatchString(c) {
			t.Fatalf("NormalizeHostCode(%q) = %q, not canonical", s, c)
		}
		again, err := NormalizeHostCode(c)
		if err != nil || again != c {
			t.Fatalf("not idempotent: %q -> %q -> %q, %v", s, c, again, err)
		}
	})
}

// hcInvite is a host code's invite: no suggested region, an hc_ id.
func hcInvite(i *Invite) {
	i.InviteID = "hc_0123456789abcdef"
	i.Region = InviteRegion{}
}

func TestHostCodeInviteValidate(t *testing.T) {
	now := t0.Add(time.Hour)
	open := func(mod func(*Invite)) error {
		_, _, err := OpenInvite(inviteEnv(t, mod, kRoot1, nil), Fingerprint(pubOf(kRoot1)), now)
		return err
	}
	if err := open(hcInvite); err != nil {
		t.Fatalf("host code invite without regions: %v", err)
	}
	regions := []InviteRegion{{ID: "sa", Label: "South America"}, {ID: "eu-west", Label: "Europe West"}}
	if err := open(func(i *Invite) { hcInvite(i); i.Regions = regions }); err != nil {
		t.Fatalf("host code invite with regions: %v", err)
	}
	// A normal invite may carry regions too.
	if err := open(func(i *Invite) { i.Regions = regions[:1] }); err != nil {
		t.Fatalf("invite with regions: %v", err)
	}
	many := make([]InviteRegion, MaxInviteRegions+1)
	for k := range many {
		many[k] = InviteRegion{ID: "r" + strings.Repeat("x", k%10) + string(rune('a'+k%26)) + string(rune('a'+k/26)), Label: "Region"}
	}
	for name, mod := range map[string]func(*Invite){
		"inv_ without a region":  func(i *Invite) { i.Region = InviteRegion{} },
		"hc_ with only a label":  func(i *Invite) { hcInvite(i); i.Region.Label = "South America" },
		"hc_ locked empty":       func(i *Invite) { hcInvite(i); i.Region.Locked = true },
		"bad region id in list":  func(i *Invite) { hcInvite(i); i.Regions = []InviteRegion{{ID: "South America", Label: "x"}} },
		"empty label in list":    func(i *Invite) { hcInvite(i); i.Regions = []InviteRegion{{ID: "sa"}} },
		"region twice in list":   func(i *Invite) { hcInvite(i); i.Regions = []InviteRegion{regions[0], regions[0]} },
		"33 regions":             func(i *Invite) { hcInvite(i); i.Regions = many },
		"other id prefix":        func(i *Invite) { i.InviteID = "xx_0123" },
		"hc_ with capital":       func(i *Invite) { i.InviteID = "hc_ABC" },
		"label with a line feed": func(i *Invite) { hcInvite(i); i.Regions = []InviteRegion{{ID: "sa", Label: "a\nb"}} },
	} {
		if err := open(mod); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// 32 regions are fine.
	if err := ValidateInviteRegions(many[:MaxInviteRegions]); err != nil {
		t.Fatalf("32 regions: %v", err)
	}
}

func TestInviteRegionsRoundTrip(t *testing.T) {
	regions := []InviteRegion{{ID: "sa", Label: "South America"}, {ID: "us-east", Label: "US East"}}
	e := inviteEnv(t, func(i *Invite) { hcInvite(i); i.Regions = regions }, kRoot1, nil)
	code, err := EncodeCode(e)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeCode(code)
	if err != nil {
		t.Fatal(err)
	}
	inv, _, err := OpenInvite(back, Fingerprint(pubOf(kRoot1)), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Regions) != 2 || inv.Regions[1] != regions[1] {
		t.Fatalf("regions %+v", inv.Regions)
	}
	if !inv.AllowsRegion("sa") || inv.AllowsRegion("eu") {
		t.Fatal("AllowsRegion")
	}

	// Without regions the field is left out entirely, so every invite made
	// before host codes keeps its exact bytes.
	p, _ := inviteEnv(t, nil, kRoot1, nil).PayloadBytes()
	if strings.Contains(string(p), "regions") {
		t.Fatalf("payload without regions mentions them: %s", p)
	}
	any := Invite{}
	if !any.AllowsRegion("xx") {
		t.Fatal("an invite without regions allows any region")
	}
	locked := Invite{Region: InviteRegion{ID: "sa", Label: "South America", Locked: true}}
	if !locked.AllowsRegion("sa") || locked.AllowsRegion("eu") {
		t.Fatal("a locked region allows only itself")
	}

	// An app from before host codes decodes the payload without the field
	// (encoding/json ignores unknown fields): it is not strict.
	p, _ = e.PayloadBytes()
	var old struct {
		V        int          `json:"v"`
		InviteID string       `json:"invite_id"`
		Region   InviteRegion `json:"region"`
	}
	if err := json.Unmarshal(p, &old); err != nil || old.InviteID != "hc_0123456789abcdef" {
		t.Fatalf("old decoder: %+v %v", old, err)
	}
}

func TestReplyToHostCode(t *testing.T) {
	r := exampleReply()
	r.InviteID = "hc_0123456789abcdef"
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if !IsHostCodeID(r.InviteID) || IsHostCodeID("inv_0123") || IsHostCodeID("hc_") || IsHostCodeID("hc_A") {
		t.Fatal("IsHostCodeID")
	}
}

func TestOpenInviteTrusted(t *testing.T) {
	now := t0.Add(time.Hour)
	a := TrustAnchors{Roots: []ed25519.PublicKey{pubOf(kRoot1)}, Recovery: []ed25519.PublicKey{pubOf(kRecovery)}, ListID: testListID}
	none := TrustState{}
	deleg := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeList, ScopeInvite)
	listOnly := delegationEnv(t, kRoot1, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeList)

	// The game's shipped root, directly and through the publishing key.
	inv, err := OpenInviteTrusted(inviteEnv(t, hcInvite, kRoot1, nil), a, none, now)
	if err != nil || inv.InviteID != "hc_0123456789abcdef" {
		t.Fatalf("root-signed: %+v %v", inv, err)
	}
	if _, err := OpenInviteTrusted(inviteEnv(t, hcInvite, kPub1, deleg), a, none, now); err != nil {
		t.Fatalf("delegated: %v", err)
	}
	if _, err := OpenInviteTrusted(inviteEnv(t, hcInvite, kRecovery, nil), a, none, now); err != nil {
		t.Fatalf("recovery-signed: %v", err)
	}

	// A root learned from a list (keys.next) after the zip was made.
	learned := TrustState{LearnedRoots: keys(kRoot2), Revoked: []string{}}
	deleg2 := delegationEnv(t, kRoot2, kPub2, testListID, t0.Add(-day), t0.Add(100*day), ScopeInvite)
	withRoot2 := func(i *Invite) { hcInvite(i); i.CreatorKeys = keys(kRoot1, kRoot2) }
	if _, err := OpenInviteTrusted(inviteEnv(t, withRoot2, kPub2, deleg2), a, learned, now); err != nil {
		t.Fatalf("learned root's delegation: %v", err)
	}
	onlyRoot2 := func(i *Invite) { hcInvite(i); i.CreatorKeys = keys(kRoot2) }
	if _, err := OpenInviteTrusted(inviteEnv(t, onlyRoot2, kRoot2, nil), a, learned, now); err != nil {
		t.Fatalf("learned root: %v", err)
	}

	revoked := TrustState{LearnedRoots: keys(kRoot2), Revoked: keys(kRoot1)}
	strangerDeleg := delegationEnv(t, kStranger, kPub1, testListID, t0.Add(-day), t0.Add(100*day), ScopeInvite)
	for _, c := range []struct {
		name string
		e    Envelope
		st   TrustState
	}{
		// Another creator's invite, even naming itself as the root.
		{"unknown root", inviteEnv(t, func(i *Invite) { hcInvite(i); i.CreatorKeys = keys(kStranger) }, kStranger, nil), none},
		{"unknown root's delegation", inviteEnv(t, hcInvite, kPub1, strangerDeleg), none},
		// Signed by a trusted root but naming an extra key the game does not trust.
		{"names an untrusted root", inviteEnv(t, func(i *Invite) { hcInvite(i); i.CreatorKeys = keys(kRoot1, kStranger) }, kRoot1, nil), none},
		{"names an unknown recovery key", inviteEnv(t, func(i *Invite) { hcInvite(i); i.RecoveryKeys = keys(kStranger) }, kRoot1, nil), none},
		{"learned root not learned yet", inviteEnv(t, onlyRoot2, kRoot2, nil), none},
		{"revoked root", inviteEnv(t, hcInvite, kRoot1, nil), revoked},
		{"revoked root's delegation", inviteEnv(t, func(i *Invite) { hcInvite(i); i.CreatorKeys = keys(kRoot2) }, kPub1, deleg), revoked},
		{"wrong list id", inviteEnv(t, func(i *Invite) { hcInvite(i); i.ListID = "lst_0000000000000000" }, kRoot1, nil), none},
		{"delegation for lists only", inviteEnv(t, hcInvite, kPub1, listOnly), none},
		{"expired", inviteEnv(t, func(i *Invite) { hcInvite(i); i.ExpiresAt = t0.Add(30 * time.Minute) }, kRoot1, nil), none},
	} {
		if _, err := OpenInviteTrusted(c.e, a, c.st, now); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	// Refusals that are about trust say so.
	_, err = OpenInviteTrusted(inviteEnv(t, hcInvite, kRoot1, nil), a, revoked, now)
	if !errors.Is(err, ErrUntrustedInvite) {
		t.Fatalf("revoked: %v", err)
	}
	bad := TrustState{LearnedRoots: []string{"nope"}}
	if _, err := OpenInviteTrusted(inviteEnv(t, hcInvite, kRoot1, nil), a, bad, now); err == nil {
		t.Fatal("a broken trust state was accepted")
	}
}
