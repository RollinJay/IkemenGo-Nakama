package supervisor

// The live acceptance test of the server runtime (spec §8 T2b): real PostgreSQL, Nakama and
// Caddy from the programs manifest, on the test ports only. It runs with
//
//	IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 [IKEMEN_HOST_PROGRAMS_CACHE=<dir>] go test -run TestLive ./nakama/host/internal/supervisor
//
// IKEMEN_HOST_PROGRAMS_CACHE keeps the downloads (about 60 MB) between runs.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/pg"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/wakelock"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	udprelay "github.com/ikemen-engine/Ikemen-GO/nakama/udp-relay/relay"
)

// livePorts is one fixed test instance of spec §7.
type livePorts struct {
	api, pg, https, http, relay int
}

var liveInstances = []livePorts{
	{api: 17350, pg: 54399, https: 18443, http: 18080, relay: 17363},
	{api: 17450, pg: 54398, https: 18444, http: 18081, relay: 17463},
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

func (p livePorts) tcp() []int {
	return []int{p.api - 2, p.api - 1, p.api, p.api + 1, p.pg, p.https, p.http}
}

func (p livePorts) free() bool {
	for _, port := range p.tcp() {
		if !tcpFree(port) {
			return false
		}
	}
	return udpFree(p.relay)
}

// syncLog collects the supervisor's terminal output for the failure report.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// shortTempDir is a temporary folder with a short path. t.TempDir's folder (the test's name
// and a random number, under macOS's long $TMPDIR) can make run/pg/.s.PGSQL.<port> one byte
// longer than a Unix socket path may be on macOS (103), and PostgreSQL then falls back to TCP.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ihl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestLiveServer(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_TEST") != "1" || os.Getenv("IKEMEN_HOST_LIVE") != "1" {
		t.Skip("set IKEMEN_HOST_TEST=1 and IKEMEN_HOST_LIVE=1 to run real PostgreSQL, Nakama and Caddy")
	}
	var ports livePorts
	instances := liveInstances
	// IKEMEN_HOST_LIVE_INSTANCE=<n> uses only test instance n (0 or 1), for parallel test runs.
	if n, err := strconv.Atoi(os.Getenv("IKEMEN_HOST_LIVE_INSTANCE")); err == nil && n >= 0 && n < len(liveInstances) {
		instances = liveInstances[n : n+1]
	}
	for _, p := range instances {
		if p.free() {
			ports = p
			break
		}
	}
	if ports.api == 0 {
		t.Skip("the test ports are in use (another test instance runs)")
	}
	t.Logf("test ports: %+v", ports)
	minBackoff = time.Second // the crash restarts below
	defer func() { minBackoff = MinBackoff }()
	root := filepath.Join(shortTempDir(t), "data")
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Programs, from the manifest (and the download cache).
	ctx := context.Background()
	inst := &programs.Installer{St: st}
	host := store.DefaultHostConfig()
	for _, p := range programs.All {
		ictx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		ref, err := inst.Install(ictx, p, "")
		cancel()
		if err != nil {
			t.Fatalf("install %s: %v", p, err)
		}
		host.Programs[string(p)] = ref
	}
	host.Caddy.HTTPSPort, host.Caddy.HTTPPort = ports.https, ports.http
	host.Relay.Enabled, host.Relay.Port = true, ports.relay
	if err := st.SaveHost(host); err != nil {
		t.Fatal(err)
	}

	// One creator server with settings whose ranking title would break a naive YAML file.
	const id, game, publicHost = "creator", "mygame", "creator.ikemen.test"
	c := store.ServerConfig{ID: id, Role: store.RoleCreator, Enabled: true, Title: "My Game Online", Region: "us-west",
		RegionLabel: "US West", PublicHost: publicHost, PublicPort: 443, ServerKey: randHex(12), ModulesSource: "embedded"}
	c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres = ports.api, ports.api+1, ports.pg
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	digest, err := hostproto.ModulesDigest(ikemenmodules.FS)
	if err != nil {
		t.Fatal(err)
	}
	title := "It's \"quoted\"\n# console: {address: 0.0.0.0}"
	ranking, _ := json.Marshal(map[string]any{"default": map[string]any{"preset": "elo_upset_rule",
		"titles": []any{map[string]any{"name": title, "top": 10}}}})
	gs := hostproto.GameSettings{V: 1, Game: game, Build: "MyGameOnline1", Title: "My Game Online", CreatorName: "Example Creator",
		NakamaVersion: "3.41.0", Modules: hostproto.ModulesRef{Digest: digest,
			URL: "https://" + publicHost + "/.well-known/ikemen/modules/" + strings.Repeat("ab", 32) + ".tar.gz", SHA256: strings.Repeat("ab", 32)},
		Ranking: ranking, RankedRules: json.RawMessage(`{"default":{"best_of":3,"rounds":2,"time":99}}`),
		RankedEnv: map[string]string{"IKEMEN_RANKED_CLAIM_MINUTES": "15"}, StunServers: []string{"stun.example.org:3478"}, RelayRecommended: true}
	raw, err := hostproto.CompactSettings(gs)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSettings(id, raw); err != nil {
		t.Fatal(err)
	}

	wakelock.ResetCalls()
	term := &syncLog{}
	sv := New(st, term)
	runCtx, stop := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- sv.Run(runCtx) }()
	stopped := false
	shutdown := func() {
		if stopped {
			return
		}
		stopped = true
		stop()
		select {
		case err := <-runDone:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(3 * time.Minute):
			t.Errorf("Run did not return after its context ended")
		}
	}
	defer func() {
		shutdown()
		if t.Failed() || testing.Verbose() {
			t.Logf("supervisor output:\n%s", term.String())
			for _, f := range []string{"creator-postgres.log", "creator-nakama.log", "caddy.log"} {
				lines, _ := tailLines(st.Path("logs", f), 40)
				t.Logf("%s (last lines):\n%s", f, strings.Join(lines, "\n"))
			}
		}
	}()

	waitRunning := func(what string, tolerateFailed ...bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			for _, s := range sv.Status() {
				if s.ID == id && s.Components[Nakama] == Running && s.Components[Postgres] == Running {
					return
				}
				if s.ID == id && s.Components[Nakama] == Failed && len(tolerateFailed) == 0 {
					t.Fatalf("%s: the server failed: %s", what, s.LastError)
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("%s: the server is not running after 5 minutes", what)
	}
	waitRunning("start")

	// PostgreSQL listens on its private Unix socket only (host-machine-4), and Nakama's
	// database role is no superuser (creator-vs-host-2).
	if runtime.GOOS != "windows" && !pg.SocketFits(st.Path("run", "pg"), ports.pg) {
		// Only when even the short temporary folder's path is too long ($TMPDIR is very long):
		// the TCP fallback is what the server should do then.
		t.Logf("the temporary folder's path is too long for a Unix socket; PostgreSQL uses TCP port %d", ports.pg)
	} else if runtime.GOOS != "windows" {
		if !tcpFree(ports.pg) {
			t.Errorf("PostgreSQL listens on TCP port %d", ports.pg)
		}
		if _, err := os.Stat(st.Path("run", "pg", ".s.PGSQL."+strconv.Itoa(ports.pg))); err != nil {
			t.Errorf("no PostgreSQL socket in run/pg: %v", err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(st.Path("servers", id), "database.yml")); err != nil || !strings.Contains(string(b), `"nakama:`) || strings.Contains(string(b), "ikemen_admin") {
		t.Errorf("database.yml does not use the nakama role: %v", err)
	}

	// Nakama's healthcheck on 127.0.0.1.
	api := "http://127.0.0.1:" + strconv.Itoa(ports.api)
	if code, _ := httpDo(t, http.DefaultClient, "GET", api+"/healthcheck", "", nil); code != 200 {
		t.Fatalf("healthcheck: %d", code)
	}

	// The local TLS chain: Caddy on the HTTPS port with SNI = the public host, trusted through
	// Caddy's local CA (test mode: tls internal).
	tlsClient := caddyClient(t, st.Path("caddy", "data"), publicHost, ports.https)
	base := "https://" + publicHost
	if code, _ := httpDo(t, tlsClient, "GET", base+"/healthcheck", "", nil); code != 200 {
		t.Fatalf("healthcheck through Caddy: %d", code)
	}
	if err := os.MkdirAll(st.Path("public", id), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(st.Path("public", id, "servers.json"), []byte(`{"test":true}`), 0o600)
	code, body := httpDo(t, tlsClient, "GET", base+"/.well-known/ikemen/servers.json", "", nil)
	if code != 200 || strings.TrimSpace(string(body)) != `{"test":true}` {
		t.Errorf("servers.json through Caddy: %d %s", code, body)
	}
	if code, _ := httpDo(t, tlsClient, "GET", base+"/v2/rpc/ikemen_ranked_list?http_key=x", "", nil); code != 403 {
		t.Errorf("http_key through Caddy: %d, want 403", code)
	}

	// The UDP relay uses this machine's relay secret.
	relaySecret, _ := st.RelaySecret()
	session := udprelay.SessionID([]byte(relaySecret), "m.node", "a", "b")
	token := udprelay.Sign([]byte(relaySecret), session, 0, time.Now().Add(time.Minute).Unix())
	if ans := udpExchange(t, ports.relay, append([]byte{udprelay.MsgJoin}, token...)); len(ans) == 0 || ans[0] != 'C' {
		t.Errorf("relay join answered %q", ans)
	}

	// The storage guard: a player's own writes and deletes in ikemen_ collections are refused;
	// the modules' own writes work.
	sessionToken := authenticate(t, api, c.ServerKey)
	bearer := map[string]string{"Authorization": "Bearer " + sessionToken}
	code, body = httpDo(t, http.DefaultClient, "PUT", api+"/v2/storage",
		`{"objects":[{"collection":"ikemen_rating","key":"mygame","value":"{\"rating\":3000}"}]}`, bearer)
	if code != 403 || !strings.Contains(string(body), "belongs to the server") {
		t.Errorf("player write to ikemen_rating: %d %s, want 403", code, body)
	} else {
		t.Logf("player write to ikemen_rating refused: %d %s", code, body)
	}
	code, body = httpDo(t, http.DefaultClient, "PUT", api+"/v2/storage/delete",
		`{"object_ids":[{"collection":"ikemen_rating","key":"mygame"}]}`, bearer)
	if code != 403 {
		t.Errorf("player delete in ikemen_rating: %d %s, want 403", code, body)
	}
	// Writes to any other collection are refused too (a player could fill the server's disk);
	// so are groups, which the game does not use.
	if code, body = httpDo(t, http.DefaultClient, "PUT", api+"/v2/storage",
		`{"objects":[{"collection":"notes","key":"a","value":"{\"x\":1}"}]}`, bearer); code != 403 ||
		!strings.Contains(string(body), "Players cannot store objects") {
		t.Errorf("player write to a collection of their own: %d %s, want 403", code, body)
	}
	if code, body = httpDo(t, http.DefaultClient, "POST", api+"/v2/group", `{"name":"griefers"}`, bearer); code != 403 {
		t.Errorf("player group create: %d %s, want 403", code, body)
	}
	lobby := rpc(t, api, bearer, "ikemen_lobby_create", `{"game":"mygame","build":"MyGameOnline1","settings":{"name":"test"}}`)
	found := rpc(t, api, bearer, "ikemen_lobby_find", fmt.Sprintf(`{"code":%q}`, lobby["code"]))
	if lobby["code"] == nil || found["match_id"] != lobby["match_id"] {
		t.Errorf("the lobby module's own write to ikemen_lobby_codes: create %v, find %v", lobby, found)
	}

	// Logs: the ranking check ran, Nakama loaded the modules, nothing secret was written, and
	// Nakama wrote no log file of its own.
	sup, _ := os.ReadFile(st.Path("logs", "supervisor.log"))
	if !strings.Contains(string(sup), "["+id+"] ikemen ranking: ") {
		t.Errorf("no rankcheck lines in the supervisor log")
	}
	nk, _ := os.ReadFile(st.Path("logs", id+"-nakama.log"))
	if !strings.Contains(string(nk), "IKEMEN GO Nakama modules loaded") {
		t.Errorf("Nakama did not load the modules")
	}
	checkNoSecretsInLogs(t, st)
	filepath.WalkDir(st.Path("servers", id, "nakama-data"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".log") {
			t.Errorf("Nakama wrote a log file: %s", p)
		}
		return nil
	})
	if calls := strings.Join(wakelock.Calls(), ","); !strings.HasPrefix(calls, "hold") {
		t.Errorf("wake lock calls: %q", calls)
	}
	stat := sv.Status()
	if len(stat) != 1 || stat[0].Components[Caddy] != Running || stat[0].Components[Relay] != Running ||
		stat[0].CertObtained || stat[0].Started.IsZero() || !stat[0].KeptAwake {
		t.Errorf("status: %+v", stat)
	}

	// Ranked reset (Nakama stopped, the DELETEs, started again) and a backup (stop, copy, start).
	if err := sv.ResetRanked(ctx, id, game); err != nil {
		t.Errorf("ranked reset: %v", err)
	}
	waitRunning("after the ranked reset")
	path, err := sv.Backup(ctx, id)
	if err != nil {
		t.Errorf("backup: %v", err)
	} else if fi, err := os.Stat(path); err != nil || fi.Size() < 1<<20 {
		t.Errorf("backup file: %v %v", fi, err)
	}
	waitRunning("after the backup")

	// Nakama ends on its own (killed by its pid, which this test's supervisor started): the
	// server is marked failed, stopped and started again after the backoff.
	killNakama := func() {
		t.Helper()
		pidText, err := os.ReadFile(st.Path("run", id+"-nakama.pid"))
		if err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(string(pidText), "\n")
		pid, _ := strconv.Atoi(strings.TrimSpace(line))
		proc, err := os.FindProcess(pid)
		if err != nil || pid <= 0 {
			t.Fatalf("nakama pid %d: %v", pid, err)
		}
		proc.Kill()
		sawFailed := false
		deadline := time.Now().Add(20 * time.Second)
		for !sawFailed && time.Now().Before(deadline) {
			for _, s := range sv.Status() {
				sawFailed = sawFailed || (s.ID == id && s.Components[Nakama] != Running)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !sawFailed {
			t.Error("a killed Nakama was not noticed")
		}
		waitRunning("after Nakama was killed", true)
	}
	killNakama()
	killNakama() // a second crash soon after waits twice as long
	if sup, _ := os.ReadFile(st.Path("logs", "supervisor.log")); !strings.Contains(string(sup), "nakama exited unexpectedly") ||
		!strings.Contains(string(sup), "starting it again in 1s") || !strings.Contains(string(sup), "starting it again in 2s") {
		t.Error("the crashes and the restarts with backoff are not in the supervisor log")
	}
	if code, _ := httpDo(t, tlsClient, "GET", base+"/healthcheck", "", nil); code != 200 {
		t.Errorf("healthcheck after restarts: %d", code)
	}

	// Caddy ends on its own: it is started again after the backoff.
	if b, err := os.ReadFile(st.Path("run", "caddy.pid")); err != nil {
		t.Error(err)
	} else {
		line, _, _ := strings.Cut(string(b), "\n")
		pid, _ := strconv.Atoi(strings.TrimSpace(line))
		if p, err := os.FindProcess(pid); err == nil && pid > 0 {
			p.Kill()
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			time.Sleep(200 * time.Millisecond)
			b2, _ := os.ReadFile(st.Path("run", "caddy.pid"))
			if st, _ := sv.MachineStatus(); st[Caddy] == Running && len(b2) > 0 && !bytes.Equal(b, b2) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Caddy was not started again")
			}
		}
		if code, _ := httpDo(t, tlsClient, "GET", base+"/healthcheck", "", nil); code != 200 {
			t.Errorf("healthcheck through the restarted Caddy: %d", code)
		}
	}

	// A scratch server for the engine's live tests turns the guard off (runtime.env
	// IKEMEN_STORAGE_GUARD=off, here through the server's extra Nakama arguments).
	c.ExtraNakamaArgs = []string{"--runtime.env", "IKEMEN_STORAGE_GUARD=off"}
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	if err := sv.RestartServer(ctx, id); err != nil {
		t.Fatalf("restart: %v", err)
	}
	sessionToken = authenticate(t, api, c.ServerKey)
	bearer = map[string]string{"Authorization": "Bearer " + sessionToken}
	if code, body := httpDo(t, http.DefaultClient, "PUT", api+"/v2/storage",
		`{"objects":[{"collection":"ikemen_rating","key":"mygame","value":"{\"rating\":3000}"}]}`, bearer); code != 200 {
		t.Errorf("player write with the guard off: %d %s", code, body)
	}
	if b, _ := os.ReadFile(st.Path("servers", id, "nakama.yml")); bytes.Contains(b, []byte("IKEMEN_STORAGE_GUARD")) {
		t.Error("ikemen-host itself wrote the guard switch")
	}

	// The ranked reset deletes the game's ratings, rating pairs and ranking state (written
	// here by the player, with the guard off) and keeps another game's.
	var acct struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if code, b := httpDo(t, http.DefaultClient, "GET", api+"/v2/account", "", bearer); code != 200 || json.Unmarshal(b, &acct) != nil || acct.User.ID == "" {
		t.Fatalf("account: %d %s", code, b)
	}
	seeded := []struct{ collection, key, value string }{
		{"ikemen_rating", game, `{"rating":3000}`},
		{"ikemen_rating", "othergame", `{"rating":3000}`},
		{"ikemen_rating_pairs", "pair", `{"game":"` + game + `"}`},
		{"ikemen_ranking_state", game, `{"x":1}`},
	}
	var writes, reads []map[string]string
	for _, o := range seeded {
		writes = append(writes, map[string]string{"collection": o.collection, "key": o.key, "value": o.value})
		reads = append(reads, map[string]string{"collection": o.collection, "key": o.key, "user_id": acct.User.ID})
	}
	wb, _ := json.Marshal(map[string]any{"objects": writes})
	if code, b := httpDo(t, http.DefaultClient, "PUT", api+"/v2/storage", string(wb), bearer); code != 200 {
		t.Fatalf("seed ranked data: %d %s", code, b)
	}
	if err := sv.ResetRanked(ctx, id, game); err != nil {
		t.Fatalf("ranked reset: %v", err)
	}
	waitRunning("after the second ranked reset")
	rb, _ := json.Marshal(map[string]any{"object_ids": reads})
	code, body = httpDo(t, http.DefaultClient, "POST", api+"/v2/storage", string(rb), bearer)
	var left struct {
		Objects []struct{ Collection, Key string }
	}
	if code != 200 || json.Unmarshal(body, &left) != nil {
		t.Fatalf("read after the reset: %d %s", code, body)
	}
	if len(left.Objects) != 1 || left.Objects[0].Collection != "ikemen_rating" || left.Objects[0].Key != "othergame" {
		t.Errorf("after the ranked reset the player still has %+v, want only ikemen_rating/othergame", left.Objects)
	}

	// Stop: everything goes, nothing listens, no process is left.
	shutdown()
	for _, s := range sv.Status() {
		for comp, state := range s.Components {
			if state != Stopped {
				t.Errorf("%s is %s after the stop", comp, state)
			}
		}
	}
	for _, port := range ports.tcp() {
		if !tcpFree(port) {
			t.Errorf("port %d still in use after the stop", port)
		}
	}
	if !udpFree(ports.relay) {
		t.Errorf("relay port %d still in use", ports.relay)
	}
	if pids, _ := filepath.Glob(st.Path("run", "*.pid")); len(pids) != 0 {
		t.Errorf("pid files left: %v", pids)
	}
	if left := processesUnder(st.Path("programs")); len(left) > 0 {
		t.Errorf("processes left running: %v", left)
	}
	if calls := wakelock.Calls(); len(calls) == 0 || calls[len(calls)-1] != "release" {
		t.Errorf("wake lock not released: %v", calls)
	}
}

// caddyClient trusts Caddy's local CA and sends every connection for host to
// 127.0.0.1:httpsPort.
func caddyClient(t *testing.T, dataDir, host string, httpsPort int) *http.Client {
	t.Helper()
	var pem []byte
	deadline := time.Now().Add(30 * time.Second)
	for {
		var err error
		if pem, err = os.ReadFile(caddy.LocalCARoot(dataDir)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Caddy's local CA root: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("bad local CA root")
	}
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(httpsPort))
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		Proxy:           nil,
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: host},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if h, _, _ := net.SplitHostPort(addr); h != host {
				return nil, errors.New("unexpected host " + addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, target)
		},
	}}
}

func httpDo(t *testing.T, c *http.Client, method, url, body string, headers map[string]string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Errorf("%s %s: %v", method, url, err)
		return 0, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func authenticate(t *testing.T, api, serverKey string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", api+"/v2/account/authenticate/device?create=true",
		strings.NewReader(fmt.Sprintf(`{"id":"ikemen-host-live-%s"}`, randHex(8))))
	req.SetBasicAuth(serverKey, "")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Token string }
	b, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(b, &out); err != nil || out.Token == "" {
		t.Fatalf("authenticate: %d %s", resp.StatusCode, b)
	}
	return out.Token
}

// rpc calls a module RPC with the player's session and returns the decoded answer.
func rpc(t *testing.T, api string, headers map[string]string, id, payload string) map[string]any {
	t.Helper()
	body, _ := json.Marshal(payload)
	code, b := httpDo(t, http.DefaultClient, "POST", api+"/v2/rpc/"+id, string(body), headers)
	if code != 200 {
		t.Errorf("rpc %s: %d %s", id, code, b)
		return nil
	}
	var env struct{ Payload string }
	var out map[string]any
	if json.Unmarshal(b, &env) != nil || json.Unmarshal([]byte(env.Payload), &out) != nil {
		t.Errorf("rpc %s: %s", id, b)
	}
	return out
}

func udpExchange(t *testing.T, port int, msg []byte) []byte {
	t.Helper()
	c, err := net.Dial("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write(msg)
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		t.Errorf("relay: %v", err)
		return nil
	}
	return buf[:n]
}

func checkNoSecretsInLogs(t *testing.T, st *store.Store) {
	t.Helper()
	secrets := KnownSecrets(st)
	files, _ := filepath.Glob(st.Path("logs", "*"))
	if len(files) == 0 {
		t.Error("no log files")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Error(err)
			continue
		}
		for _, s := range secrets {
			if len(s) >= minSecretLen && bytes.Contains(b, []byte(s)) {
				t.Errorf("%s holds a secret (length %d)", filepath.Base(f), len(s))
			}
		}
	}
}

// processesUnder lists running processes whose executable lies under dir (Linux only; other
// systems return nothing).
func processesUnder(dir string) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	var out []string
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exe, err := exePath(pid)
		if err == nil && underAny(exe, []string{dir}) {
			out = append(out, fmt.Sprintf("%d %s", pid, exe))
		}
	}
	return out
}
