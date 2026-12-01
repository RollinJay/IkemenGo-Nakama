package hostproto

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"testing/fstest"
	"time"
)

// testdata/vectors.json holds fixed keys (32-byte seeds in hex), the
// example settings and modules with their digests, and one envelope of
// each kind: its exact payload bytes, the names of the keys that sign it
// (in order), the envelope, and for invites and replies the code. Ed25519
// signatures are deterministic, so Sign(kind, payload, keys...) must give
// the envelope's signatures exactly. Codes must decode to the envelope;
// their exact text may change with the DEFLATE implementation.

type vectorKey struct {
	Seed        string `json:"seed"`
	Public      string `json:"public"`
	KeyID       string `json:"key_id"`
	Fingerprint string `json:"fingerprint"`
}

type vectorEnv struct {
	Kind     Kind     `json:"kind"`
	Signers  []string `json:"signers"`
	Payload  string   `json:"payload"`
	Envelope Envelope `json:"envelope"`
	Code     string   `json:"code,omitempty"`
}

type vectorsFile struct {
	Comment     string               `json:"comment"`
	Now         time.Time            `json:"now"`
	Keys        map[string]vectorKey `json:"keys"`
	TypedPrefix string               `json:"typed_prefix"` // what a volunteer types: 12 characters of the root fingerprint
	Settings    struct {
		Raw    string `json:"raw"`
		Digest string `json:"digest"`
	} `json:"settings"`
	Modules struct {
		Files  map[string]string `json:"files"`
		Digest string            `json:"digest"`
	} `json:"modules"`
	Envelopes map[string]vectorEnv `json:"envelopes"`
}

var vectorKeyNames = map[string]ed25519.PrivateKey{
	"root":       kRoot1,
	"recovery":   kRecovery,
	"publishing": kPub1,
	"host":       testKey("host-volunteer"),
}

func vectorModules() map[string]string {
	return map[string]string{
		"main.lua":           "local nk = require(\"nakama\")\nrequire(\"ikemen_ranking\")\n",
		"ikemen_ranking.lua": "local M = {}\nreturn M\n",
		"README.txt":         "not a module: ignored by the digest\n",
	}
}

func buildVectors(t testing.TB) vectorsFile {
	var f vectorsFile
	f.Comment = "Test vectors of nakama/hostproto (see vectors_test.go). Seeds are sha256(\"ikemen-host test key: <name>\"); never use them for anything real."
	f.Now = t0
	f.Keys = map[string]vectorKey{}
	for name, k := range vectorKeyNames {
		pub := pubOf(k)
		f.Keys[name] = vectorKey{Seed: hex.EncodeToString(k.Seed()), Public: FormatPublicKey(pub), KeyID: KeyID(pub), Fingerprint: Fingerprint(pub)}
	}
	f.TypedPrefix = Fingerprint(pubOf(kRoot1))[:14]

	raw := exampleSettingsRaw(t)
	f.Settings.Raw = string(raw)
	f.Settings.Digest = SettingsDigest(raw)

	f.Modules.Files = vectorModules()
	fsys := fstest.MapFS{}
	for name, content := range f.Modules.Files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	d, err := ModulesDigest(fsys)
	if err != nil {
		t.Fatal(err)
	}
	f.Modules.Digest = d

	host := vectorKeyNames["host"]
	add := func(name string, kind Kind, payload any, deleg *Envelope, signers ...string) {
		p := mustJSON(t, payload)
		var keys []ed25519.PrivateKey
		for _, s := range signers {
			keys = append(keys, vectorKeyNames[s])
		}
		e := mustSign(t, kind, p, keys...)
		e.Delegation = deleg
		v := vectorEnv{Kind: kind, Signers: signers, Payload: string(p), Envelope: e}
		if kind == KindInvite || kind == KindReply {
			if v.Code, err = EncodeCode(e); err != nil {
				t.Fatal(err)
			}
		}
		if f.Envelopes == nil {
			f.Envelopes = map[string]vectorEnv{}
		}
		f.Envelopes[name] = v
	}

	deleg := Delegation{V: 1, ListID: testListID, Key: keyText(kPub1), IssuedAt: t0.Add(-day), ExpiresAt: t0.Add(119 * day), Scope: []string{ScopeList, ScopeInvite}}
	add("delegation", KindDelegation, deleg, nil, "root")
	delegEnv := f.Envelopes["delegation"].Envelope

	add("invite", KindInvite, Invite{
		V: 1, InviteID: "inv_5c2f9a0d7e31b4a6", ListID: testListID, IssuedAt: t0, ExpiresAt: t0.Add(14 * day),
		CreatorName: "Example Creator", CreatorKeys: keys(kRoot1), RecoveryKeys: keys(kRecovery),
		ListURLs: []string{"https://creator.example.org/.well-known/ikemen/servers.json"},
		Region:   InviteRegion{ID: "sa", Label: "South America", Locked: true},
		Settings: raw, SettingsDigest: SettingsDigest(raw), HostAppMin: "1.0.0",
	}, &delegEnv, "publishing")

	add("reply", KindReply, Reply{
		V: 1, InviteID: "inv_5c2f9a0d7e31b4a6", ListID: testListID, SettingsDigest: SettingsDigest(raw),
		CreatedAt: t0.Add(2 * time.Hour), HostKey: keyText(host), Operator: "Alex", AppVersion: "1.0.0",
		Server: ReplyServer{ID: "demo-sa", Name: "Demo Fighters Online (South America)", Region: "sa", RegionLabel: "South America",
			Host: "volunteer.example.net", Port: 443, SSL: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"},
		Relay: true, PublishConsent: true,
	}, nil, "host")

	entries := []ServerEntry{exampleEntry("demo-us-west", "creator.example.org", testKey("host-creator"))}
	sa := exampleEntry("demo-sa", "volunteer.example.net", host)
	sa.Name, sa.Region, sa.RegionLabel, sa.Operator = "Demo Fighters Online (South America)", "sa", "South America", "Alex"
	entries = append(entries, sa)
	add("server_list", KindServerList, ServerList{
		V: 1, ListID: testListID, Seq: s0, IssuedAt: t0, ExpiresAt: t0.Add(30 * day), Game: "demo", Title: "Demo Fighters Online",
		Settings: raw, SettingsDigest: SettingsDigest(raw), DefaultServer: "demo-us-west",
		Mirrors: []string{"https://volunteer.example.net/.well-known/ikemen/servers.json"}, Servers: entries,
	}, &delegEnv, "publishing")

	add("server_info", KindServerInfo, ServerInfo{
		V: 1, ServerID: "demo-sa", Host: "volunteer.example.net", Game: "demo", Build: "DemoOnline1", Region: "sa",
		SettingsDigest: SettingsDigest(raw), ModulesDigest: d, NakamaVersion: "3.41.0", AppVersion: "1.0.0",
		ListID: testListID, ListSeq: s0, CreatorSeenAt: t0.Add(3 * time.Hour), Relay: true, SignedAt: t0.Add(3*time.Hour + 2*time.Minute),
	}, nil, "host")

	add("release_sums", KindReleaseSums, ReleaseSums{
		V: 1, Repo: "example/ikemen-fork", Tag: "v0.99.1", Commit: hex64('a')[:40], SumsSHA256: hex64('b'), ModulesDigest: d,
	}, nil, "root")
	return f
}

func readVectors(t testing.TB) vectorsFile {
	raw, err := os.ReadFile(filepath.Join("testdata", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f vectorsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestVectorsFile(t *testing.T) {
	f := buildVectors(t)
	if !*update {
		// A code that decodes to the same envelope stays as recorded, so a
		// new DEFLATE implementation does not invalidate the file.
		old := readVectors(t)
		for name, v := range f.Envelopes {
			if o, ok := old.Envelopes[name]; ok && o.Code != "" {
				if e, err := DecodeCode(o.Code); err == nil && reflect.DeepEqual(e, v.Envelope) {
					v.Code = o.Code
					f.Envelopes[name] = v
				}
			}
		}
	}
	data, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	writeOrCompare(t, "vectors.json", append(data, '\n'))
}

func TestVectors(t *testing.T) {
	f := readVectors(t)
	keys := map[string]ed25519.PrivateKey{}
	for name, k := range f.Keys {
		seed, err := hex.DecodeString(k.Seed)
		if err != nil || len(seed) != ed25519.SeedSize {
			t.Fatalf("key %s: bad seed", name)
		}
		priv := ed25519.NewKeyFromSeed(seed)
		pub := pubOf(priv)
		if FormatPublicKey(pub) != k.Public || KeyID(pub) != k.KeyID || Fingerprint(pub) != k.Fingerprint {
			t.Fatalf("key %s: public text, id or fingerprint differ", name)
		}
		keys[name] = priv
	}
	if SettingsDigest([]byte(f.Settings.Raw)) != f.Settings.Digest {
		t.Fatal("settings digest differs")
	}
	if _, err := ParseSettings([]byte(f.Settings.Raw)); err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for name, content := range f.Modules.Files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	if d, err := ModulesDigest(fsys); err != nil || d != f.Modules.Digest {
		t.Fatalf("modules digest %s, %v; want %s", d, err, f.Modules.Digest)
	}

	names := make([]string, 0, len(f.Envelopes))
	for name := range f.Envelopes {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) != 6 {
		t.Fatalf("%d envelopes, want one of each of the 6 kinds", len(names))
	}
	for _, name := range names {
		v := f.Envelopes[name]
		t.Run(name, func(t *testing.T) {
			var signers []ed25519.PrivateKey
			for _, s := range v.Signers {
				signers = append(signers, keys[s])
			}
			e, err := Sign(v.Kind, []byte(v.Payload), signers...)
			if err != nil {
				t.Fatal(err)
			}
			e.Delegation = v.Envelope.Delegation
			if !reflect.DeepEqual(e, v.Envelope) {
				t.Fatalf("Sign gives another envelope:\n got %+v\nwant %+v", e, v.Envelope)
			}
			round, err := UnmarshalEnvelope(MarshalEnvelope(e))
			if err != nil || !reflect.DeepEqual(round, e) {
				t.Fatalf("marshal round trip: %v", err)
			}
			if p, err := e.PayloadBytes(); err != nil || string(p) != v.Payload {
				t.Fatal("payload bytes differ")
			}
			if v.Code != "" {
				d, err := DecodeCode(v.Code)
				if err != nil || !reflect.DeepEqual(d, e) {
					t.Fatalf("code does not decode to the envelope: %v", err)
				}
				c, err := EncodeCode(e)
				if err != nil {
					t.Fatal(err)
				}
				if d, err := DecodeCode(c); err != nil || !reflect.DeepEqual(d, e) {
					t.Fatalf("code round trip: %v", err)
				}
			}
			root := []ed25519.PublicKey{pubOf(keys["root"])}
			var openErr error
			switch v.Kind {
			case KindDelegation:
				_, openErr = OpenDelegation(e, root, testListID, f.Now)
			case KindInvite:
				_, _, openErr = OpenInvite(e, f.TypedPrefix, f.Now)
			case KindReply:
				_, openErr = OpenReply(e)
			case KindServerList:
				a := TrustAnchors{Roots: root, Recovery: []ed25519.PublicKey{pubOf(keys["recovery"])}, ListID: testListID}
				_, _, openErr = VerifyList(e, a, TrustState{}, f.Now)
			case KindServerInfo:
				_, openErr = OpenServerInfo(e, pubOf(keys["host"]))
			case KindReleaseSums:
				_, openErr = OpenReleaseSums(e, root)
			}
			if openErr != nil {
				t.Fatalf("open: %v", openErr)
			}
		})
	}
}
