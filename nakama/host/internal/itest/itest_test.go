//go:build linux

package itest

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/cli"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// instance is one data folder with its fixed test ports (spec §7).
type instance struct {
	name                 string
	root                 string
	api, pg, https, http int
	relay, ui            int
	host                 string // public test name
	proc                 *exec.Cmd
	done                 chan struct{}
}

func (in *instance) tcpPorts() []int {
	ps := []int{in.ui}
	if in.api != 0 {
		ps = append(ps, in.api-2, in.api-1, in.api, in.api+1, in.pg, in.https, in.http)
	}
	return ps
}

func tcpFree(port int) bool {
	for _, h := range []string{"127.0.0.1", ""} {
		l, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}

func udpFree(port int) bool {
	c, err := net.ListenPacket("udp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// productionPorts must never change during the test (spec §7.2 production guard).
var productionPorts = []int{443, 7348, 7349, 7350, 7351, 7358, 7359, 7360, 7361, 7362, 8080, 8443}

// listeners snapshots the sockets listening on the production ports.
func listeners(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("ss", "-H", "-ltnu").Output()
	if err != nil {
		t.Skipf("ss is needed for the production guard: %v", err)
	}
	var keep []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		local := f[4]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		p, err := strconv.Atoi(local[i+1:])
		if err != nil {
			continue
		}
		for _, pp := range productionPorts {
			if p == pp {
				keep = append(keep, f[0]+" "+local)
			}
		}
	}
	sort.Strings(keep)
	return strings.Join(keep, "\n")
}

type harness struct {
	t       *testing.T
	all     []*instance
	bin     string
	scratch string
	env     []string
}

func (h *harness) cmd(ctx context.Context, in *instance, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, h.bin, append([]string{"--data", in.root}, args...)...)
	c.Env = h.env
	return c
}

// run runs one ikemen-host command and returns its stdout; a failure stops the test.
func (h *harness) run(in *instance, args ...string) string {
	h.t.Helper()
	out, err := h.try(in, args...)
	if err != nil {
		for _, in := range h.all {
			h.dumpLogs(in)
		}
		h.t.Fatalf("ikemen-host %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (h *harness) try(in *instance, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	c := h.cmd(ctx, in, args...)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	if err != nil {
		return stdout.String() + "\n--- stderr ---\n" + stderr.String(), err
	}
	return stdout.String(), nil
}

// start runs the supervisor of in in the background.
func (h *harness) start(in *instance) {
	h.t.Helper()
	log, err := os.Create(filepath.Join(h.scratch, in.name+"-run.log"))
	if err != nil {
		h.t.Fatal(err)
	}
	c := exec.Command(h.bin, "--data", in.root, "run", "--no-browser", "--ui-port", strconv.Itoa(in.ui))
	c.Env = h.env
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		h.t.Fatal(err)
	}
	in.proc, in.done = c, make(chan struct{})
	go func() { c.Wait(); log.Close(); close(in.done) }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := api.ReadSupervisorFile(in.root); err == nil {
			if _, _, err := api.Handoff(context.Background(), in.root); err == nil {
				return
			}
		}
		select {
		case <-in.done:
			b, _ := os.ReadFile(filepath.Join(h.scratch, in.name+"-run.log"))
			h.t.Fatalf("%s: the supervisor exited while starting:\n%s", in.name, b)
		default:
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s: the supervisor did not answer", in.name)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// stop asks the supervisor to quit and waits; a supervisor that does not stop is killed (only
// the processes this test started).
func (h *harness) stop(in *instance) {
	if in.proc == nil {
		return
	}
	select {
	case <-in.done:
		in.proc = nil
		return
	default:
	}
	in.proc.Process.Signal(syscall.SIGTERM)
	select {
	case <-in.done:
	case <-time.After(2 * time.Minute):
		h.t.Errorf("%s: the supervisor did not stop on SIGTERM; killing it", in.name)
		syscall.Kill(-in.proc.Process.Pid, syscall.SIGKILL)
		<-in.done
	}
	in.proc = nil
}

// state is GET /api/state of a running supervisor, through the CLI.
func (h *harness) state(in *instance) api.State {
	h.t.Helper()
	var st api.State
	if err := json.Unmarshal([]byte(h.run(in, "--json", "status")), &st); err != nil {
		h.t.Fatal(err)
	}
	return st
}

// waitRunning waits until a server's Nakama runs.
func (h *harness) waitRunning(in *instance, id string) {
	h.t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	for {
		st := h.state(in)
		for _, v := range st.Servers {
			if v.Config.ID == id && v.Status != nil && v.Status.Components["nakama"] == "running" {
				return
			}
		}
		if time.Now().After(deadline) {
			h.dumpLogs(in)
			h.t.Fatalf("%s: server %s did not start", in.name, id)
		}
		time.Sleep(time.Second)
	}
}

func (h *harness) dumpLogs(in *instance) {
	for _, f := range []string{"supervisor.log", "ikemen-host.log", "caddy.log"} {
		b, _ := os.ReadFile(filepath.Join(in.root, "logs", f))
		if len(b) > 6000 {
			b = b[len(b)-6000:]
		}
		h.t.Logf("%s %s:\n%s", in.name, f, b)
	}
}

// caddyClient is a game-like HTTPS client for test names: names map to 127.0.0.1 and the
// instances' Caddy CAs are trusted.
func caddyClient(t *testing.T, roots ...string) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	for _, r := range roots {
		b, err := os.ReadFile(caddy.LocalCARoot(filepath.Join(r, "caddy", "data")))
		if err != nil {
			t.Fatalf("Caddy's local CA: %v", err)
		}
		pool.AppendCertsFromPEM(b)
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		Proxy:           nil,
		TLSClientConfig: &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, _ := net.SplitHostPort(addr)
			if !strings.HasSuffix(host, ".ikemen.test") {
				return nil, errors.New("unexpected host " + host)
			}
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		},
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func get(t *testing.T, c *http.Client, u string) []byte {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", u, resp.StatusCode, b)
	}
	return b
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

// copyTree copies a folder (test fixtures only).
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// processesUnder lists running processes whose executable lies under dir (Linux).
func processesUnder(dir string) []string {
	var out []string
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		if err == nil && strings.HasPrefix(exe, dir+string(filepath.Separator)) {
			out = append(out, fmt.Sprintf("%d %s", pid, exe))
		}
	}
	return out
}

// verifyServed fetches a served list and verifies it as a game does: from the directory of
// its servers.json (keys, recovery keys, list id, min_seq), first the snapshot, then the
// download on top of the state the snapshot gave.
func verifyServed(t *testing.T, gameDir string, served []byte) hostproto.ServerList {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(gameDir, "data", "online", "servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f hostproto.ClientProfilesFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if f.Directory == nil || f.Directory.Snapshot == nil {
		t.Fatalf("servers.json has no directory snapshot: %s", b)
	}
	anchors, err := f.Directory.Anchors()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_, st, err := hostproto.VerifyList(*f.Directory.Snapshot, anchors, hostproto.TrustState{}, now)
	if err != nil {
		t.Fatalf("the shipped snapshot does not verify: %v", err)
	}
	env, err := hostproto.UnmarshalEnvelope(served)
	if err != nil {
		t.Fatal(err)
	}
	l, _, err := hostproto.VerifyList(env, anchors, st, now)
	if err != nil {
		t.Fatalf("the served list does not verify with the game's anchors: %v", err)
	}
	return l
}

func TestLive(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_TEST") != "1" || os.Getenv("IKEMEN_HOST_LIVE") != "1" {
		t.Skip("set IKEMEN_HOST_TEST=1 and IKEMEN_HOST_LIVE=1 to run real PostgreSQL, Nakama and Caddy")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the integration test runs on Linux")
	}
	scratch := t.TempDir()
	creatorIn := &instance{name: "creator", root: filepath.Join(scratch, "creator"), api: 17350, pg: 54399,
		https: 18443, http: 18080, relay: 17363, ui: 17380, host: "creator.ikemen.test"}
	volIn := &instance{name: "volunteer", root: filepath.Join(scratch, "volunteer"), api: 17450, pg: 54398,
		https: 18444, http: 18081, ui: 17385, host: "volunteer.ikemen.test"}
	extIn := &instance{name: "external", root: filepath.Join(scratch, "external"), ui: 17382}
	for _, in := range []*instance{creatorIn, volIn, extIn} {
		for _, p := range in.tcpPorts() {
			if !tcpFree(p) {
				t.Skipf("test port %d is in use (another test runs); try again later", p)
			}
		}
	}
	// The creator's join service for host codes listens on 17381 (inbox_port in test mode), so
	// no instance's page may use it.
	if !tcpFree(17381) {
		t.Skip("test port 17381 (the creator's join service) is in use")
	}
	if !udpFree(creatorIn.relay) {
		t.Skipf("test relay port %d is in use", creatorIn.relay)
	}
	before := listeners(t)

	// The program, built from this tree.
	bin := filepath.Join(scratch, "ikemen-host")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X main.version=itest", "./nakama/host")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	h := &harness{t: t, bin: bin, scratch: scratch, all: []*instance{creatorIn, volIn, extIn}}
	cas := []string{caddy.LocalCARoot(filepath.Join(creatorIn.root, "caddy", "data")),
		caddy.LocalCARoot(filepath.Join(volIn.root, "caddy", "data"))}
	h.env = append(os.Environ(), "IKEMEN_HOST_TEST=1",
		cli.TestResolveEnv+"=creator.ikemen.test=127.0.0.1,volunteer.ikemen.test=127.0.0.1",
		cli.TestCAEnv+"="+strings.Join(cas, string(os.PathListSeparator)),
		"IKEMEN_HOST_AUTOSTART_DIR="+filepath.Join(scratch, "autostart"))
	t.Cleanup(func() {
		for _, in := range []*instance{creatorIn, volIn, extIn} {
			h.stop(in)
		}
		for _, in := range []*instance{creatorIn, volIn, extIn} {
			if left := processesUnder(in.root); len(left) > 0 {
				t.Errorf("%s: processes left running: %v", in.name, left)
			}
			for _, p := range in.tcpPorts() {
				if !tcpFree(p) {
					t.Errorf("%s: port %d still in use", in.name, p)
				}
			}
		}
		if after := listeners(t); after != before {
			t.Errorf("the production ports changed:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	// A game folder: the fork's bare data folder and online script.
	gameDir := filepath.Join(scratch, "game")
	copyTree(t, filepath.Join(repoRoot(t), "data"), filepath.Join(gameDir, "data"))
	copyTree(t, filepath.Join(repoRoot(t), "external", "script"), filepath.Join(gameDir, "external", "script"))
	for _, f := range []string{"root.pass", "rec.pass"} {
		if err := os.WriteFile(filepath.Join(scratch, f), []byte("test-passphrase-"+f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Creator: setup from an answers file, then the supervisor.
	creatorAnswers := filepath.Join(scratch, "creator.json")
	writeJSON(t, creatorAnswers, map[string]any{
		"programs": "download", "game_dir": gameDir,
		"game": "demo", "build": "DemoOnline1", "title": "Demo Fighters Online", "creator_name": "Demo Maker",
		"server_id": "demo-main", "region": "us-west", "region_label": "US West",
		"ranking":      map[string]any{"default": map[string]any{"preset": "elo_upset_rule", "levels": map[string]any{"label": "Power level", "start": 9001, "top": 1000000000}}},
		"ranked_rules": map[string]any{"default": map[string]any{"best_of": 3, "rounds": 2, "time": 99}},
		"stun_servers": []string{"stun.example.org:3478"},
		"public":       map[string]any{"kind": "test", "host": creatorIn.host, "port": creatorIn.https},
		"ports": map[string]any{"caddy_https": creatorIn.https, "caddy_http": creatorIn.http, "nakama_api": creatorIn.api,
			"postgres": creatorIn.pg, "relay": creatorIn.relay},
		"relay": true, "autostart": true,
		"root_key":           map[string]any{"backup_out": "creator-root.ikkey", "passphrase_file": "root.pass"},
		"recovery_key":       map[string]any{"out": "creator-recovery.ikkey", "passphrase_file": "rec.pass", "saved": true},
		"write_game_profile": true, "add_menu_items": false,
	})
	out := h.run(creatorIn, "setup", "creator", "--answers", creatorAnswers)
	t.Logf("creator setup:\n%s", out)
	for _, f := range []string{"creator-root.ikkey", "creator-recovery.ikkey"} {
		if _, err := os.Stat(filepath.Join(scratch, f)); err != nil {
			t.Fatalf("key file %s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(creatorIn.root, "bin", "ikemen-host")); err != nil {
		t.Errorf("autostart did not copy the program into <root>/bin: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(scratch, "autostart")); len(ents) == 0 {
		t.Errorf("autostart wrote nothing into IKEMEN_HOST_AUTOSTART_DIR")
	}
	h.start(creatorIn)
	h.waitRunning(creatorIn, "demo-main")
	if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthcheck", creatorIn.api)); err != nil || resp.StatusCode != 200 {
		t.Fatalf("creator Nakama healthcheck: %v", err)
	} else {
		resp.Body.Close()
	}
	game := caddyClient(t, creatorIn.root)
	get(t, game, fmt.Sprintf("https://%s:%d/healthcheck", creatorIn.host, creatorIn.https))
	infoEnv, err := hostproto.UnmarshalEnvelope(get(t, game, fmt.Sprintf("https://%s:%d/.well-known/ikemen/info.json", creatorIn.host, creatorIn.https)))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := infoEnv.VerifySelf(hostproto.KindServerInfo); err != nil {
		t.Fatalf("creator info.json: %v", err)
	}
	served := get(t, game, fmt.Sprintf("https://%s:%d/.well-known/ikemen/servers.json", creatorIn.host, creatorIn.https))
	if l := verifyServed(t, gameDir, served); len(l.Servers) != 1 || l.Servers[0].ID != "demo-main" {
		t.Fatalf("first list: %+v", l.Servers)
	}
	if b, _ := os.ReadFile(filepath.Join(creatorIn.root, "logs", "supervisor.log")); !bytes.Contains(b, []byte("ikemen ranking:")) {
		t.Errorf("no rankcheck lines in the creator's supervisor log")
	}

	// 2. Invite (CLI through the running supervisor's API).
	code := strings.TrimSpace(strings.SplitN(h.run(creatorIn, "invite", "create", "--region", "sa", "--label", "South America",
		"--note", "test volunteer", "--days", "7"), "\n", 2)[0])
	if !strings.HasPrefix(code, hostproto.PrefixInvite) {
		t.Fatalf("invite code: %q", code)
	}
	fp := strings.TrimSpace(h.run(creatorIn, "key", "fingerprint"))
	if len(fp) != 19 {
		t.Fatalf("fingerprint %q", fp)
	}
	inviteFile := filepath.Join(scratch, "demo-sa.ikinvite")
	os.WriteFile(inviteFile, []byte(code+"\n"), 0o600)

	// 3. Volunteer: setup from the invite, then the supervisor.
	volAnswers := filepath.Join(scratch, "volunteer.json")
	writeJSON(t, volAnswers, map[string]any{
		"programs": "download", "operator": "Volunteer One", "server_id": "demo-sa",
		"public": map[string]any{"kind": "test", "host": volIn.host, "port": volIn.https},
		"ports": map[string]any{"caddy_https": volIn.https, "caddy_http": volIn.http, "nakama_api": volIn.api,
			"postgres": volIn.pg},
		"relay": false, "publish_consent": true,
	})
	// A wrong fingerprint stops the join at its first step.
	if out, err := h.try(volIn, "setup", "join", "@"+inviteFile, "--fingerprint", "AAAA-AAAA-AAAA", "--answers", volAnswers); err == nil ||
		!strings.Contains(out, "not made by the person whose fingerprint you typed") {
		t.Fatalf("join with a wrong fingerprint: %v\n%s", err, out)
	}
	out = h.run(volIn, "setup", "join", "@"+inviteFile, "--fingerprint", fp[:14], "--answers", volAnswers)
	t.Logf("volunteer setup:\n%s", out)
	h.start(volIn)
	h.waitRunning(volIn, "demo-sa")
	reply := strings.TrimSpace(h.run(volIn, "reply", "demo-sa"))
	if !strings.HasPrefix(reply, hostproto.PrefixReply) {
		t.Fatalf("reply code: %q", reply)
	}

	// 4. Approve on the creator: the remote checks run against the volunteer's real Caddy and
	// Nakama, then the list is published with both servers.
	out = h.run(creatorIn, "approve", reply, "--yes")
	t.Logf("approve:\n%s", out)
	served = get(t, game, fmt.Sprintf("https://%s:%d/.well-known/ikemen/servers.json", creatorIn.host, creatorIn.https))
	l := verifyServed(t, gameDir, served)
	if len(l.Servers) != 2 {
		t.Fatalf("the served list has %d servers, want 2", len(l.Servers))
	}
	var regionalEntry *hostproto.ServerEntry
	for i := range l.Servers {
		if l.Servers[i].ID == "demo-sa" {
			regionalEntry = &l.Servers[i]
		}
	}
	if regionalEntry == nil || regionalEntry.Status != hostproto.StatusActive || regionalEntry.Host != volIn.host ||
		regionalEntry.Port != volIn.https || regionalEntry.Operator != "Volunteer One" {
		t.Fatalf("regional entry: %+v", regionalEntry)
	}
	// The regional server is reachable as the list says (its own Caddy, its local CA).
	both := caddyClient(t, creatorIn.root, volIn.root)
	get(t, both, fmt.Sprintf("https://%s:%d/healthcheck", regionalEntry.Host, regionalEntry.Port))
	hosts := h.run(creatorIn, "hosts", "list")
	if !strings.Contains(hosts, "demo-sa") {
		t.Errorf("hosts list:\n%s", hosts)
	}

	// 5. The volunteer's mirror sees the approval (its mirror job runs when the supervisor
	// starts, so it is restarted).
	h.stop(volIn)
	h.start(volIn)
	deadline := time.Now().Add(2 * time.Minute)
	for {
		st := h.state(volIn)
		var m *api.ServerView
		for i := range st.Servers {
			if st.Servers[i].Config.ID == "demo-sa" {
				m = &st.Servers[i]
			}
		}
		if m != nil && m.Mirror != nil && m.Mirror.Listed && !m.Mirror.CreatorSeenAt.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			h.dumpLogs(volIn)
			t.Fatalf("the volunteer's mirror did not see its approval")
		}
		time.Sleep(time.Second)
	}
	mirrored := get(t, both, fmt.Sprintf("https://%s:%d/.well-known/ikemen/servers.json", volIn.host, volIn.https))
	if ml := verifyServed(t, gameDir, mirrored); ml.Seq != l.Seq {
		t.Errorf("the mirror serves seq %d, the creator %d", ml.Seq, l.Seq)
	}

	// 6. A ranking change on the creator is published and followed by the regional host
	// automatically (data-only settings, spec §2.4.3); its mirror job runs at its start.
	digestOf := func(in *instance, id string) string {
		for _, v := range h.state(in).Servers {
			if v.Config.ID == id && v.Settings != nil {
				return v.Settings.Digest
			}
		}
		return ""
	}
	oldDigest := digestOf(volIn, "demo-sa")

	// The ranking preview runs the creator's own ikemen_ranking_preview RPC (http_key, on
	// 127.0.0.1) through the running supervisor's API.
	{
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		c, err := api.Dial(ctx, creatorIn.root)
		if err != nil {
			cancel()
			t.Fatalf("dial the creator's supervisor: %v", err)
		}
		var prev struct {
			Game     string          `json:"game"`
			Problems json.RawMessage `json:"problems"`
		}
		err = c.Do(ctx, http.MethodPost, "/api/ranking/preview", map[string]any{"server": "demo-main", "game": "demo",
			"ranking": map[string]any{"default": map[string]any{"preset": "glicko2"}}}, &prev)
		c.Close()
		cancel()
		// An empty Lua table encodes as {} or [].
		if pr := strings.TrimSpace(string(prev.Problems)); err != nil || prev.Game != "demo" || (pr != "" && pr != "[]" && pr != "{}" && pr != "null") {
			t.Fatalf("ranking preview: %+v %v", prev, err)
		}
	}

	rankFile := filepath.Join(scratch, "ranking.json")
	writeJSON(t, rankFile, map[string]any{"default": map[string]any{"preset": "glicko2"}})
	out = h.run(creatorIn, "ranking", "set", "demo-main", "--ranking", rankFile)
	t.Logf("ranking set:\n%s", out)
	newDigest := digestOf(creatorIn, "demo-main")
	if newDigest == "" || newDigest == oldDigest {
		t.Fatalf("the creator's settings digest did not change: %s", newDigest)
	}
	h.waitRunning(creatorIn, "demo-main")
	h.stop(volIn)
	h.start(volIn)
	deadline = time.Now().Add(3 * time.Minute)
	for digestOf(volIn, "demo-sa") != newDigest {
		if time.Now().After(deadline) {
			h.dumpLogs(volIn)
			t.Fatalf("the regional host did not follow the ranking change")
		}
		time.Sleep(time.Second)
	}
	h.waitRunning(volIn, "demo-sa")

	// 7. A list-only creator for the running creator server (as if it were an existing server):
	// keys, settings imported from its nakama.yml, the list exported to a folder that a test
	// HTTPS server serves; ikemen-host starts no PostgreSQL, Nakama or Caddy for it.
	var creatorCfg struct {
		ServerKey string `json:"server_key"`
	}
	b, err := os.ReadFile(filepath.Join(creatorIn.root, "servers", "demo-main", "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(b, &creatorCfg)
	exportDir := filepath.Join(scratch, "export")
	env := probetest.New(t)
	extHost := &exportHost{}
	_, extPort := env.Server(t, extHost)
	extAnswers := filepath.Join(scratch, "external.json")
	writeJSON(t, extAnswers, map[string]any{
		"game": "demo", "build": "DemoOnline1", "title": "Demo Fighters Online", "creator_name": "Demo Maker",
		"server_id": "demo-main", "region": "us-west", "region_label": "US West",
		"existing": map[string]any{"public_host": "export.ikemen.test", "public_port": extPort, "server_key": creatorCfg.ServerKey,
			"nakama_version": "3.41.0", "nakama_yaml": filepath.Join(creatorIn.root, "servers", "demo-main", "nakama.yml"),
			"export_dir": exportDir, "stun_servers": []string{"stun.example.org:3478"}, "relay_recommended": true},
		"root_key":     map[string]any{"backup_out": "external-root.ikkey", "passphrase_file": "root.pass"},
		"recovery_key": map[string]any{"skip": true, "skip_understood": true},
	})
	out = h.run(extIn, "setup", "creator-external", "--answers", extAnswers)
	t.Logf("list-only creator setup:\n%s", out)
	extHost.dir.Store(&exportDir)
	extList := get(t, env.Client(), fmt.Sprintf("https://export.ikemen.test:%d/.well-known/ikemen/servers.json", extPort))
	extEnv, err := hostproto.UnmarshalEnvelope(extList)
	if err != nil {
		t.Fatal(err)
	}
	var ck struct {
		Roots  []string `json:"roots"`
		ListID string
	}
	b, _ = os.ReadFile(filepath.Join(extIn.root, "creator", "keys.json"))
	json.Unmarshal(b, &ck)
	roots, err := hostproto.ParsePublicKeys(ck.Roots)
	if err != nil {
		t.Fatal(err)
	}
	var ls struct {
		ListID string `json:"list_id"`
	}
	b, _ = os.ReadFile(filepath.Join(extIn.root, "creator", "list.json"))
	json.Unmarshal(b, &ls)
	el, _, err := hostproto.VerifyList(extEnv, hostproto.TrustAnchors{Roots: roots, ListID: ls.ListID}, hostproto.TrustState{}, time.Now())
	if err != nil {
		t.Fatalf("the exported list does not verify: %v", err)
	}
	if len(el.Servers) != 1 || el.Servers[0].Host != "export.ikemen.test" {
		t.Fatalf("exported list: %+v", el.Servers)
	}
	if _, err := os.Stat(filepath.Join(exportDir, "info.json")); err != nil {
		t.Errorf("export folder: %v", err)
	}
	h.start(extIn)
	time.Sleep(3 * time.Second)
	st := h.state(extIn)
	if !st.Roles.CreatorExternal || len(st.Servers) != 1 {
		t.Fatalf("list-only state: %+v", st.Roles)
	}
	if left := processesUnder(extIn.root); len(left) > 0 {
		t.Errorf("the list-only creator runs programs: %v", left)
	}
	if st.Machine.Components["caddy"] == "running" {
		t.Errorf("the list-only creator runs Caddy")
	}
	h.stop(extIn)

	// 8. Ranked reset on the creator (spec §7.2 6): a wrong confirmation is refused; the right
	// one clears the game's ranked data and Nakama is back up.
	if out, err := h.try(creatorIn, "ranked-reset", "demo-main", "--game", "demo", "--confirm", "RESET other"); err == nil {
		t.Fatalf("ranked-reset with a wrong confirmation was accepted:\n%s", out)
	}
	out = h.run(creatorIn, "ranked-reset", "demo-main", "--game", "demo", "--confirm", "RESET demo")
	t.Logf("ranked-reset:\n%s", out)
	h.waitRunning(creatorIn, "demo-main")

	h.stop(volIn)
	h.stop(creatorIn)
}

// exportHost serves an export folder under /.well-known/ikemen/, as the existing web server
// of a list-only creator would.
type exportHost struct{ dir atomic.Pointer[string] }

func (e *exportHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel, ok := strings.CutPrefix(r.URL.Path, "/.well-known/ikemen/")
	dir := e.dir.Load()
	if !ok || dir == nil || strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(*dir, filepath.FromSlash(rel)))
}
