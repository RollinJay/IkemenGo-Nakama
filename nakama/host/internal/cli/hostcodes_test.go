package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func TestHostCodeCommands(t *testing.T) {
	for _, args := range [][]string{{"hostcode", "--help"}, {"hostcode", "help"}, {"requests", "-h"}} {
		var io testIO
		if c := Main(args, io.env(false)); c != 0 || !strings.Contains(io.out.String(), "ikemen-host") {
			t.Fatalf("%v: %d %q", args, c, io.out.String())
		}
	}
	var h testIO
	if Main([]string{"--help"}, h.env(false)); !strings.Contains(h.out.String(), "hostcode new") || !strings.Contains(h.out.String(), "requests list") {
		t.Fatalf("help: %q", h.out.String())
	}

	env := probetest.New(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	root := c.St.Root
	c.St.Close() // the commands open the data folder themselves
	run := func(args ...string) (int, string, string) {
		t.Helper()
		var io testIO
		code := Main(append([]string{"--data", root}, args...), io.env(false))
		return code, io.out.String(), io.err.String()
	}

	for _, bad := range [][]string{
		{"hostcode"}, {"hostcode", "frob"}, {"hostcode", "cancel"}, {"hostcode", "new", "--region", "Not An Id"},
		{"hostcode", "new", "--region", "zz"}, {"requests", "accept"}, {"requests", "list", "x"},
	} {
		if code, _, _ := run(bad...); code != 2 {
			t.Errorf("%v: exit %d, want 2", bad, code)
		}
	}
	if code, _, e := run("hostcode", "new", "--uses", "101"); code != 1 || !strings.Contains(e, "1-100") {
		t.Fatalf("101 uses: %d %q", code, e)
	}
	code, out, errOut := run("hostcode", "new", "--note", "for Toni", "--uses", "2", "--days", "5", "--region", "sa", "--region", "zz:Zed Land")
	if code != 0 {
		t.Fatalf("hostcode new: %d %q", code, errOut)
	}
	hc := strings.TrimSpace(out)
	if n, err := hostproto.NormalizeHostCode(hc); err != nil || n != hc {
		t.Fatalf("printed %q", out)
	}
	if !strings.Contains(errOut, "type the host code "+hc) || !strings.Contains(errOut, "2 uses") {
		t.Fatalf("message: %q", errOut)
	}
	code, out, _ = run("--json", "hostcode", "list")
	var recs []creator.HostCodeRecord
	if err := json.Unmarshal([]byte(out), &recs); code != 0 || err != nil || len(recs) != 1 || recs[0].Code != hc ||
		len(recs[0].Regions) != 2 || recs[0].Regions[0].Label != "South America" || recs[0].Regions[1].Label != "Zed Land" {
		t.Fatalf("list: %d %q", code, out)
	}
	if code, out, _ = run("hostcode", "list"); code != 0 || !strings.Contains(out, "0 of 2 used") || !strings.Contains(out, "for Toni") {
		t.Fatalf("list: %q", out)
	}

	// A request (with settings the creator never had, so the checks stop before any network).
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ls, _ := creator.LoadListState(st)
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	r := hostproto.Reply{V: 1, InviteID: recs[0].ID, ListID: ls.ListID, SettingsDigest: "sha256:" + strings.Repeat("0", 64),
		CreatedAt: time.Now().UTC(), HostKey: hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey)), Operator: "Toni",
		Server: hostproto.ReplyServer{ID: "demo-sa", Name: "Demo SA", Region: "sa", RegionLabel: "South America",
			Host: "toni.ikemen.test", Port: 443, SSL: true, ServerKey: "0123456789abcdef0123"}, PublishConsent: true}
	b, _ := json.Marshal(r)
	e, _ := hostproto.Sign(hostproto.KindReply, b, key)
	reply, _ := hostproto.EncodeCode(e)
	req, err := creator.AddRequest(st, hc, reply, "198.51.100.9")
	st.Close()
	if err != nil {
		t.Fatal(err)
	}

	if code, out, e := run("requests", "list"); code != 0 || !strings.Contains(out, req.RequestID) || !strings.Contains(out, "pending") ||
		!strings.Contains(out, "toni.ikemen.test:443") || !strings.Contains(e, "1 waiting") {
		t.Fatalf("requests list: %d %q %q", code, out, e)
	}
	if code, out, _ := run("requests", "check", req.RequestID); code != 1 || !strings.Contains(out, "[ok  ] Answers an open host code") ||
		!strings.Contains(out, "[FAIL] Same game settings") || !strings.Contains(out, "Your note on the host code: for Toni") {
		t.Fatalf("requests check: %d %q", code, out)
	}
	if code, _, e := run("requests", "accept", req.RequestID); code != 1 || !strings.Contains(e, "did not pass") {
		t.Fatalf("requests accept: %d %q", code, e)
	}
	if code, _, e := run("requests", "decline", req.RequestID, "--reason", "Please use the same game version."); code != 0 {
		t.Fatalf("requests decline: %d %q", code, e)
	}
	code, out, _ = run("--json", "requests", "list")
	if code != 0 || !strings.Contains(out, `"status": "declined"`) || !strings.Contains(out, "Please use the same game version.") || strings.Contains(out, "ip_hash") {
		t.Fatalf("requests list: %q", out)
	}
	if code, _, e := run("requests", "decline", strings.Repeat("0", 32)); code != 1 || !strings.Contains(e, "no such request") {
		t.Fatalf("decline unknown: %d %q", code, e)
	}
	if code, _, _ := run("hostcode", "cancel", recs[0].ID); code != 0 {
		t.Fatal("cancel")
	}
	if code, out, _ := run("hostcode", "list"); code != 0 || !strings.Contains(out, "cancelled") {
		t.Fatalf("after cancel: %q", out)
	}
	if code, _, e := run("hostcode", "cancel", "hc_nope"); code != 1 || !strings.Contains(e, "no such host code") {
		t.Fatalf("cancel unknown: %d %q", code, e)
	}
}

// The hostcode help and the setup prompts name every region of the shared table.
func TestHostCodeHelpNamesEveryRegion(t *testing.T) {
	for _, r := range hostproto.Regions {
		if !strings.Contains(hostCodeHelp, r.ID) {
			t.Errorf("hostcode help does not name %s", r.ID)
		}
		if !strings.Contains(regionIDList(), r.ID) {
			t.Errorf("setup prompts do not name %s", r.ID)
		}
	}
	var l regionList
	if err := l.Set("latam"); err != nil || l[0].Label != "Central America" {
		t.Errorf("--region latam: %v %+v", err, l)
	}
}
