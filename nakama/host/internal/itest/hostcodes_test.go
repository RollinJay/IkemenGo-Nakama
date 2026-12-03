//go:build linux

package itest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/cli"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/inbox"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// TestLiveHostCodes runs the host code path end to end with real programs: a creator makes a
// host code with the CLI, two regional hosts set up from a game folder and the code, their
// requests reach the creator's join service through the creator's test Caddy, the creator
// checks and adds one and declines the other, and both hosts see the answer. It ends with the
// join service's rate limit, seen through Caddy.
//
//	IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 [IKEMEN_HOST_PROGRAMS_CACHE=<dir>] go test -v -run TestLiveHostCodes ./nakama/host/internal/itest
//
// Host codes and request ids are secrets: the test never logs them.
func TestLiveHostCodes(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_TEST") != "1" || os.Getenv("IKEMEN_HOST_LIVE") != "1" {
		t.Skip("set IKEMEN_HOST_TEST=1 and IKEMEN_HOST_LIVE=1 to run real PostgreSQL, Nakama and Caddy")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the integration test runs on Linux")
	}
	const inboxPort = 17381 // the creator's join service (host.json's inbox_port in test mode)
	scratch := t.TempDir()
	creatorIn := &instance{name: "creator", root: filepath.Join(scratch, "creator"), api: 17350, pg: 54399,
		https: 18443, http: 18080, ui: 17380, host: "creator.ikemen.test"}
	hostIn := &instance{name: "host", root: filepath.Join(scratch, "host"), api: 17450, pg: 54398,
		https: 18444, http: 18081, ui: 17385, host: "host.ikemen.test"}
	// The second host only sets up and asks; it is never started.
	host2In := &instance{name: "host2", root: filepath.Join(scratch, "host2"), api: 17550, pg: 54397,
		https: 18445, http: 18082, ui: 17386, host: "host2.ikemen.test"}
	all := []*instance{creatorIn, hostIn, host2In}
	for _, in := range all {
		for _, p := range in.tcpPorts() {
			if !tcpFree(p) {
				t.Skipf("test port %d is in use (another test runs); try again later", p)
			}
		}
	}
	if !tcpFree(inboxPort) {
		t.Skipf("test port %d is in use", inboxPort)
	}
	before := listeners(t)

	bin := filepath.Join(scratch, "ikemen-host")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X main.version=itest", "./nakama/host")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	h := &harness{t: t, bin: bin, scratch: scratch, all: all}
	var cas []string
	for _, in := range all {
		cas = append(cas, caddy.LocalCARoot(filepath.Join(in.root, "caddy", "data")))
	}
	h.env = append(os.Environ(), "IKEMEN_HOST_TEST=1",
		cli.TestResolveEnv+"=creator.ikemen.test=127.0.0.1,host.ikemen.test=127.0.0.1,host2.ikemen.test=127.0.0.1",
		cli.TestCAEnv+"="+strings.Join(cas, string(os.PathListSeparator)),
		"IKEMEN_HOST_AUTOSTART_DIR="+filepath.Join(scratch, "autostart"))
	t.Cleanup(func() {
		for _, in := range all {
			h.stop(in)
		}
		for _, in := range all {
			if left := processesUnder(in.root); len(left) > 0 {
				t.Errorf("%s: processes left running: %v", in.name, left)
			}
			for _, p := range in.tcpPorts() {
				if !tcpFree(p) {
					t.Errorf("%s: port %d still in use", in.name, p)
				}
			}
		}
		if !tcpFree(inboxPort) {
			t.Errorf("the join service's port %d is still in use", inboxPort)
		}
		if after := listeners(t); after != before {
			t.Errorf("the production ports changed:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	// The game folder; the creator's setup writes its data/online/servers.json (the list's
	// address and keys), which is all a host needs besides the code.
	gameDir := filepath.Join(scratch, "game")
	copyTree(t, filepath.Join(repoRoot(t), "data"), filepath.Join(gameDir, "data"))
	copyTree(t, filepath.Join(repoRoot(t), "external", "script"), filepath.Join(gameDir, "external", "script"))
	if err := os.WriteFile(filepath.Join(scratch, "root.pass"), []byte("test-passphrase-root\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. The creator.
	creatorAnswers := filepath.Join(scratch, "creator.json")
	writeJSON(t, creatorAnswers, map[string]any{
		"programs": "download", "game_dir": gameDir,
		"game": "demo", "build": "DemoOnline1", "title": "Demo Fighters Online", "creator_name": "Demo Maker",
		"server_id": "demo-main", "region": "us-west", "region_label": "US West",
		"stun_servers": []string{"stun.example.org:3478"},
		"public":       map[string]any{"kind": "test", "host": creatorIn.host, "port": creatorIn.https},
		"ports": map[string]any{"caddy_https": creatorIn.https, "caddy_http": creatorIn.http, "nakama_api": creatorIn.api,
			"postgres": creatorIn.pg},
		"relay":              false,
		"root_key":           map[string]any{"backup_out": "creator-root.ikkey", "passphrase_file": "root.pass"},
		"recovery_key":       map[string]any{"skip": true, "skip_understood": true},
		"write_game_profile": true, "add_menu_items": false,
	})
	t.Logf("creator setup:\n%s", h.run(creatorIn, "setup", "creator", "--answers", creatorAnswers))
	if _, err := os.Stat(filepath.Join(gameDir, "data", "online", "servers.json")); err != nil {
		t.Fatalf("the creator's setup wrote no servers.json into the game folder: %v", err)
	}
	h.start(creatorIn)
	h.waitRunning(creatorIn, "demo-main")
	game := caddyClient(t, creatorIn.root)

	// 2. A host code for one host, in one region (the code goes to stdout, the message to stderr).
	out, err := h.try(creatorIn, "hostcode", "new", "--note", "test hosts", "--uses", "1", "--days", "7", "--region", "sa:South America")
	if err != nil {
		t.Fatalf("hostcode new: %v", err) // the output holds the code: not logged
	}
	code := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	if !strings.HasPrefix(code, "HOST-") || len(code) != len("HOST-XXXX-XXXX-XXXX") {
		t.Fatalf("hostcode new printed no host code on its first line")
	}
	var codes []creator.HostCodeRecord
	if err := json.Unmarshal([]byte(h.run(creatorIn, "--json", "hostcode", "list")), &codes); err != nil || len(codes) != 1 {
		t.Fatalf("hostcode list: %d codes, %v", len(codes), err)
	}
	codeID := codes[0].ID

	// 3. Two hosts set up from the game folder and the code; each setup sends its request
	// through the creator's Caddy. A small-letter code without dashes works too.
	joinAnswers := func(in *instance, id, operator, typed string) string {
		f := filepath.Join(scratch, in.name+".json")
		writeJSON(t, f, map[string]any{
			"programs": "download", "operator": operator, "server_id": id, "region": "sa", "region_label": "South America",
			"public": map[string]any{"kind": "test", "host": in.host, "port": in.https},
			"ports": map[string]any{"caddy_https": in.https, "caddy_http": in.http, "nakama_api": in.api,
				"postgres": in.pg},
			"relay": false, "publish_consent": true,
			"game_folder": gameDir, "host_code": typed,
		})
		return f
	}
	t.Logf("host setup:\n%s", h.run(hostIn, "setup", "join", "--answers", joinAnswers(hostIn, "demo-sa", "Host One", code)))
	typed := strings.ToLower(strings.ReplaceAll(code, "-", ""))
	t.Logf("host2 setup:\n%s", h.run(host2In, "setup", "join", "--answers", joinAnswers(host2In, "demo-sa2", "Host Two", typed)))
	h.start(hostIn)
	h.waitRunning(hostIn, "demo-sa")

	// 4. Both requests wait on the creator.
	var reqs api.RequestsAnswer
	if err := json.Unmarshal([]byte(h.run(creatorIn, "--json", "requests", "list")), &reqs); err != nil {
		t.Fatal(err)
	}
	byServer := map[string]creator.HostRequest{}
	for _, r := range reqs.Requests {
		byServer[r.ServerID] = r
	}
	r1, r2 := byServer["demo-sa"], byServer["demo-sa2"]
	if reqs.Pending != 2 || r1.Status != creator.RequestPending || r2.Status != creator.RequestPending ||
		r1.CodeID != codeID || r2.CodeID != codeID || r1.Host != hostIn.host || r1.Operator != "Host One" {
		t.Fatalf("requests: %d pending; demo-sa %s (code %v) %s:%d %q; demo-sa2 %s (code %v)", reqs.Pending, r1.Status, r1.CodeID == codeID,
			r1.Host, r1.Port, r1.Operator, r2.Status, r2.CodeID == codeID)
	}

	// 5. Check (the remote checks reach the host's real Caddy and Nakama) and add the first.
	out = h.run(creatorIn, "requests", "check", r1.RequestID)
	for _, want := range []string{"Answers an open host code", "In the host code's regions", "Every check passed"} {
		if !strings.Contains(out, want) {
			t.Errorf("requests check: no %q in:\n%s", want, out)
		}
	}
	t.Logf("requests accept: %s", h.run(creatorIn, "requests", "accept", r1.RequestID))
	served := get(t, game, fmt.Sprintf("https://%s:%d/.well-known/ikemen/servers.json", creatorIn.host, creatorIn.https))
	l := verifyServed(t, gameDir, served)
	var entry *hostproto.ServerEntry
	for i := range l.Servers {
		if l.Servers[i].ID == "demo-sa" {
			entry = &l.Servers[i]
		}
	}
	if len(l.Servers) != 2 || entry == nil || entry.Status != hostproto.StatusActive || entry.Host != hostIn.host ||
		entry.Port != hostIn.https || entry.Operator != "Host One" || entry.Region != "sa" {
		t.Fatalf("the served list after the accept: %+v", l.Servers)
	}
	if err := json.Unmarshal([]byte(h.run(creatorIn, "--json", "hostcode", "list")), &codes); err != nil || len(codes) != 1 {
		t.Fatalf("hostcode list: %v", err)
	}
	if codes[0].Status != "used_up" || !slices.Equal(codes[0].UsedBy, []string{"demo-sa"}) {
		t.Errorf("the code after one use of one: status %s, used by %v", codes[0].Status, codes[0].UsedBy)
	}

	// 6. The first host sees the approval, and its mirror sees itself listed (the mirror job
	// runs when the supervisor starts, so it is restarted).
	var rs regional.RequestState
	if err := json.Unmarshal([]byte(h.run(hostIn, "--json", "request-status", "demo-sa")), &rs); err != nil || rs.Status != regional.RequestApproved {
		t.Fatalf("the host's request status: %+v %v", rs, err)
	}
	h.stop(hostIn)
	h.start(hostIn)
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var m *api.ServerView
		st := h.state(hostIn)
		for i := range st.Servers {
			if st.Servers[i].Config.ID == "demo-sa" {
				m = &st.Servers[i]
			}
		}
		if m != nil && m.Mirror != nil && m.Mirror.Listed && !m.Mirror.CreatorSeenAt.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			h.dumpLogs(hostIn)
			t.Fatalf("the host's mirror did not see itself listed")
		}
		time.Sleep(time.Second)
	}
	both := caddyClient(t, creatorIn.root, hostIn.root)
	mirrored := get(t, both, fmt.Sprintf("https://%s:%d/.well-known/ikemen/servers.json", hostIn.host, hostIn.https))
	if ml := verifyServed(t, gameDir, mirrored); ml.Seq != l.Seq {
		t.Errorf("the mirror serves seq %d, the creator %d", ml.Seq, l.Seq)
	}

	// 7. The second request is declined with a reason, which its host sees (its supervisor
	// does not run: the command asks the creator itself).
	const reason = "One host per region for now"
	h.run(creatorIn, "requests", "decline", r2.RequestID, "--reason", reason)
	out = h.run(host2In, "request-status", "demo-sa2")
	if !strings.Contains(out, "Declined by the creator: "+reason) {
		t.Errorf("the second host's request status:\n%s", out)
	}
	if err := json.Unmarshal([]byte(h.run(creatorIn, "--json", "requests", "list")), &reqs); err != nil || reqs.Pending != 0 {
		t.Errorf("requests waiting after the accept and the decline: %d %v", reqs.Pending, err)
	}

	// 8. Through Caddy: the used-up code no longer gives an invite, and wrong codes from one
	// address end in 429, which a made-up X-Forwarded-For does not get around.
	joinURL := fmt.Sprintf("https://%s:%d%s", creatorIn.host, creatorIn.https, inbox.PathInvite)
	ask := func(c string, xff string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, joinURL, nil)
		req.Header.Set(inbox.HeaderCode, c)
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		resp, err := game.Do(req)
		if err != nil {
			t.Fatalf("GET the invite through Caddy: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, string(b)
	}
	if st, body := ask(code, ""); st == http.StatusOK || strings.Contains(body, hostproto.PrefixInvite) {
		t.Errorf("the used-up code still gives an invite: %d", st)
	}
	got429 := false
	for i := 0; i < inbox.PerIPWrongCodes+inbox.PerIPRequests && !got429; i++ {
		st, body := ask("HOST-AAAA-AAAA-AAAA", "")
		switch st {
		case http.StatusTooManyRequests:
			got429 = true
		case http.StatusOK:
			t.Fatalf("a made-up code got an invite")
		default:
			if !strings.Contains(body, "error") {
				t.Fatalf("a wrong code: %d %s", st, body)
			}
		}
	}
	if !got429 {
		t.Fatalf("no 429 after %d wrong codes", inbox.PerIPWrongCodes+inbox.PerIPRequests)
	}
	if st, _ := ask("HOST-AAAA-AAAA-AAAA", "203.0.113.9"); st != http.StatusTooManyRequests {
		t.Errorf("a made-up X-Forwarded-For got around the limit: %d", st)
	}

	h.stop(hostIn)
	h.stop(creatorIn)
}
