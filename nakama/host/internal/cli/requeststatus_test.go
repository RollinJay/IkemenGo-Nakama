package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

func TestRequestStatus(t *testing.T) {
	root := testRoot(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	link := &store.CreatorLink{ListID: "lst_demo", CreatorName: "Demo Maker", InviteID: "hc_0123456789abcdef"}
	for _, id := range []string{"demo-sa", "demo-eu"} {
		if err := st.SaveServer(store.ServerConfig{ID: id, Role: store.RoleRegional, Creator: link}); err != nil {
			t.Fatal(err)
		}
	}
	// demo-sa was set up with a host code and declined; demo-eu from an invite code.
	j := `{"v":1,"server_name":"Demo SA","publish_consent":true,"host_code":"HOST-0000-0000-0000","code_id":"hc_0123456789abcdef",
"origin":"https://creator.ikemen.test","request_id":"0123456789abcdef0123456789abcdef","request_status":"declined",
"reason":"Please use the newest build.","sent_at":"2026-12-01T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(root, "servers", "demo-sa", "join.json"), []byte(j), 0o600); err != nil {
		t.Fatal(err)
	}
	st.Close()
	run := func(args ...string) (int, string, string) {
		t.Helper()
		var io testIO
		code := Main(append([]string{"--data", root}, args...), io.env(false))
		return code, io.out.String(), io.err.String()
	}
	if code, _, _ := run("request-status"); code != 2 {
		t.Fatalf("no server id: exit %d", code)
	}
	if code, out, e := run("request-status", "demo-sa"); code != 0 || !strings.Contains(out, "Declined by the creator: Please use the newest build.") {
		t.Fatalf("declined: %d %q %q", code, out, e)
	}
	if code, out, _ := run("--json", "request-status", "demo-sa"); code != 0 || !strings.Contains(out, `"status": "declined"`) || strings.Contains(out, "0123456789abcdef0123456789abcdef") || strings.Contains(out, "HOST-") {
		t.Fatalf("json: %d %q", code, out)
	}
	if code, _, e := run("request-status", "demo-eu"); code != 1 || !strings.Contains(e, "invite code") {
		t.Fatalf("invite-code server: %d %q", code, e)
	}
	var h testIO
	if Main([]string{"--help"}, h.env(false)); !strings.Contains(h.out.String(), "request-status <server-id>") {
		t.Fatalf("help: %q", h.out.String())
	}
}

func TestRequestLine(t *testing.T) {
	sent := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		rs   regional.RequestState
		want string
	}{
		{regional.RequestState{}, "Not sent yet"},
		{regional.RequestState{Sent: true, Status: "pending", SentAt: sent}, "Waiting for approval"},
		{regional.RequestState{Sent: true, Status: "approved"}, "Approved"},
		{regional.RequestState{Sent: true, Status: "declined"}, "Declined by the creator."},
		{regional.RequestState{Sent: true, Status: "expired"}, "expired"},
		{regional.RequestState{Sent: true, Status: "pending", LastError: "no answer"}, "Last check: no answer"},
	} {
		if got := requestLine(tc.rs); !strings.Contains(got, tc.want) {
			t.Errorf("%+v: %q", tc.rs, got)
		}
	}
}

// setup join without an invite code is the host code way: the answers file must name the game
// folder and the host code.
func TestSetupJoinHostCodeAnswers(t *testing.T) {
	root := testRoot(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "a.json")
	os.WriteFile(f, []byte(`{"operator":"Volunteer","game_folder":"game"}`), 0o600)
	var io testIO
	if c := Main([]string{"--data", root, "setup", "join", "--answers", f}, io.env(false)); c != 1 || !strings.Contains(io.err.String(), `"host_code"`) {
		t.Fatalf("no host code: %d %q", c, io.err.String())
	}
	os.WriteFile(f, []byte(`{"operator":"Volunteer","invite":"IKH1-INV-x"}`), 0o600)
	var io2 testIO
	if c := Main([]string{"--data", root, "setup", "join", "--answers", f}, io2.env(false)); c != 1 || !strings.Contains(io2.err.String(), "command line") {
		t.Fatalf("invite in the answers: %d %q", c, io2.err.String())
	}
	var io3 testIO
	if c := Main([]string{"--data", root, "setup", "join", "a", "b"}, io3.env(false)); c != 2 {
		t.Fatalf("two codes: %d", c)
	}
	// A relative game folder is relative to the answers file.
	a := api.Answers{GameFolder: "game"}
	resolveAnswerPaths(&a, dir)
	if a.GameFolder != filepath.Join(dir, "game") {
		t.Fatalf("game_folder %q", a.GameFolder)
	}
}
