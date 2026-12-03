//go:build linux

package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
)

// TestLiveUI drives the real ikemen-host the way the web UI does: it starts the supervisor,
// gets a session the way the browser does (the launch link of "ikemen-host open --print",
// then the cookie), and sends every request with the method, path and body shape the scripts
// in web/js send (the wizard steps' bodies are the Answers fields steps.js collects). It runs
// the creator wizard with real Nakama, PostgreSQL and Caddy, the dashboard actions, an
// invite, the volunteer's join flow on the same computer (the creator's server is stopped
// first: this test owns one Nakama, PostgreSQL and Caddy port set), the approval, and quit.
//
// Ports: UI 17380, Nakama 17348-17351, PostgreSQL 54399, Caddy 18443/18080, relay 17363.
//
//	IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 IKEMEN_HOST_PROGRAMS_CACHE=<dir> go test -run TestLiveUI ./nakama/host/internal/api
func TestLiveUI(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_TEST") != "1" || os.Getenv("IKEMEN_HOST_LIVE") != "1" {
		t.Skip("set IKEMEN_HOST_TEST=1 and IKEMEN_HOST_LIVE=1 to run real PostgreSQL, Nakama and Caddy")
	}
	const (
		uiPort, nakamaAPI, pgPort, httpsPort, httpPort, relayPort = 17380, 17350, 54399, 18443, 18080, 17363
		creatorHost, volunteerHost                                = "creator.ikemen.test", "volunteer.ikemen.test"
	)
	for _, p := range []int{uiPort, nakamaAPI - 2, nakamaAPI - 1, nakamaAPI, nakamaAPI + 1, pgPort, httpsPort, httpPort} {
		if !tcpFree(p) {
			t.Skipf("test port %d is in use", p)
		}
	}
	if !udpFree(relayPort) {
		t.Skipf("test relay port %d is in use", relayPort)
	}
	before := prodListeners(t)
	scratch := t.TempDir()
	root := filepath.Join(scratch, "data")

	bin := filepath.Join(scratch, "ikemen-host")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X main.version=v0.0.0-liveui", "./nakama/host")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	env := append(os.Environ(), "IKEMEN_HOST_TEST=1",
		"IKEMEN_HOST_TEST_RESOLVE="+creatorHost+"=127.0.0.1,"+volunteerHost+"=127.0.0.1",
		"IKEMEN_HOST_TEST_CA="+caddy.LocalCARoot(filepath.Join(root, "caddy", "data")),
		"IKEMEN_HOST_AUTOSTART_DIR="+filepath.Join(scratch, "autostart"))

	logPath := filepath.Join(scratch, "run.log")
	logf, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command(bin, "--data", root, "run", "--no-browser", "--ui-port", strconv.Itoa(uiPort))
	run.Env = env
	run.Stdout, run.Stderr = logf, logf
	run.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { run.Wait(); logf.Close(); close(done) }()
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			run.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(2 * time.Minute):
				t.Errorf("the supervisor did not stop on SIGTERM; killing it")
				syscall.Kill(-run.Process.Pid, syscall.SIGKILL)
				<-done
			}
		}
		if t.Failed() {
			b, _ := os.ReadFile(logPath)
			t.Logf("supervisor output:\n%s", b)
		}
		if left := processesUnder(root); len(left) > 0 {
			t.Errorf("processes left running: %v", left)
		}
		if after := prodListeners(t); after != before {
			t.Errorf("the production ports changed:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	// A session the way the browser gets one: the launch link, then the cookie.
	var launch string
	for deadline := time.Now().Add(30 * time.Second); ; {
		c := exec.Command(bin, "--data", root, "open", "--print")
		c.Env = env
		out, err := c.Output()
		if err == nil && strings.Contains(string(out), "/launch?t=") {
			launch = strings.TrimSpace(string(out))
			break
		}
		select {
		case <-done:
			b, _ := os.ReadFile(logPath)
			t.Fatalf("the supervisor exited:\n%s", b)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no launch link: %v %s", err, out)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if i := strings.Index(launch, "http://"); i > 0 {
		launch = strings.TrimSpace(launch[i:])
	}
	b := newBrowser(t, uiPort)
	if code := b.raw("GET", "/api/state", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("state without a session: %d, want 401", code)
	}
	resp, err := b.c.Get(launch)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(page, []byte("<script")) {
		t.Fatalf("launch: %d %s", resp.StatusCode, page)
	}
	b.secret = strings.TrimPrefix(resp.Request.URL.Fragment, "s=")
	if code := b.raw("GET", "/api/state", nil, map[string]string{"X-Ikemen-Session": ""}); code != http.StatusUnauthorized {
		t.Fatalf("state with the cookie but without the session secret: %d, want 401", code)
	}
	if code := b.raw("POST", "/api/quit", map[string]any{}, map[string]string{"Origin": "http://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("a cross-site POST: %d, want 403", code)
	}

	// The event stream, read as api.js reads it (fetch, no Origin, Sec-Fetch-Site).
	events := b.events(t)

	st := b.state()
	if st.str("system.os") != runtime.GOOS || !st.boolean("test_mode") {
		t.Fatalf("state: %v", st)
	}

	// ---- The creator's wizard (wizard.js FLOWS.creator) ----
	gameDir := filepath.Join(scratch, "game")
	copyTree(t, filepath.Join(repoRoot(t), "data"), filepath.Join(gameDir, "data"))
	copyTree(t, filepath.Join(repoRoot(t), "external", "script"), filepath.Join(gameDir, "external", "script"))
	os.WriteFile(filepath.Join(gameDir, "Ikemen_GO_Linux"), []byte("#!/bin/sh\n"), 0o755)

	step := func(name string, body map[string]any) map[string]any {
		t.Helper()
		body["flow"] = b.flow
		return b.post("/api/wizard/"+name, body)
	}
	must := func(name string, r map[string]any) map[string]any {
		t.Helper()
		if r["ok"] != true {
			for _, id := range []string{"demo-us", "demo-eu"} {
				for _, comp := range []string{"nakama", "postgres", "supervisor"} {
					if code, out := b.do("GET", "/api/servers/"+id+"/logs?component="+comp+"&n=8", nil, nil); code == 200 {
						var l struct{ Lines []string }
						json.Unmarshal(out, &l)
						t.Logf("%s %s log:\n%s", id, comp, strings.Join(l.Lines, "\n"))
					}
				}
			}
			t.Fatalf("step %s: %s", name, pretty(r))
		}
		return r
	}
	rules := map[string]any{"default": map[string]any{"best_of": 3, "rounds": 2, "time": 99}}
	pub := func(host string) map[string]any {
		return map[string]any{"kind": "test", "name": "", "sub": "", "host": host, "port": httpsPort, "alt_port": false}
	}
	// The UI sends {relay}; the fixed test ports are extra Answers fields (the UI lets the app
	// pick free ones, which could be anywhere).
	testPorts := map[string]any{"caddy_https": httpsPort, "caddy_http": httpPort, "relay": relayPort, "nakama_api": nakamaAPI, "postgres": pgPort, "ui": uiPort}
	server := "demo-us"
	rootPass := "liveui root passphrase"
	if script := os.Getenv("IKEMEN_LIVEUI_BROWSER_WIZARD"); script != "" {
		// The creator wizard clicked through in a headless browser (a script outside the repo
		// that fills the fields by their labels and presses the buttons). Only the fixed test
		// ports, which the UI has no fields for, are set through the API first.
		b.flow = "creator"
		must("ports first", step("ports", map[string]any{"check": false, "relay": true, "ports": testPorts}))
		c := exec.Command(bin, "--data", root, "open", "--print")
		c.Env = env
		link, err := c.Output()
		if err != nil {
			t.Fatalf("open --print: %v", err)
		}
		out := filepath.Join(scratch, "browser-wizard")
		if o := os.Getenv("IKEMEN_LIVEUI_BROWSER_OUT"); o != "" {
			out = o + "-wizard"
		}
		os.MkdirAll(out, 0o755)
		logName := filepath.Join(out, "node.log")
		nlog, err := os.Create(logName)
		if err != nil {
			t.Fatal(err)
		}
		nc := exec.Command("node", script, strings.TrimSpace(string(link)), out, gameDir, creatorHost, strconv.Itoa(httpsPort))
		nc.Stdout, nc.Stderr = nlog, nlog
		err = nc.Run()
		nlog.Close()
		res, _ := os.ReadFile(logName)
		t.Logf("browser wizard:\n%s", res)
		if err != nil {
			t.Fatalf("the browser wizard failed: %v", err)
		}
		rootPass = "browser root passphrase"
	} else {
		b.flow = "creator"
		must("computer check", step("computer", map[string]any{"check": true, "wan_ip": ""}))
		must("computer", step("computer", map[string]any{"check": false, "wan_ip": ""}))
		if s := b.state(); s.str("wizard.step") != "computer" || s.str("wizard.flow") != "creator" {
			t.Fatalf("wizard after computer: %v", s.get("wizard"))
		}

		b.get("/api/programs")
		step("programs", map[string]any{"check": true}) // says what is missing, downloads nothing
		if s := b.state(); s.str("wizard.step") != "computer" {
			t.Fatalf("a check moved the wizard to %s", s.str("wizard.step"))
		}
		must("programs", step("programs", map[string]any{"check": false}))

		b.post("/api/game/inspect", map[string]any{"dir": gameDir})
		must("game", step("game", map[string]any{"check": false, "game_dir": gameDir, "engine": nil}))
		b.post("/api/game/inspect", map[string]any{"dir": gameDir}) // identity's suggestions
		must("identity", step("identity", map[string]any{"check": false, "game": "demo", "build": "DemoOnline1", "title": "Demo Fighters Online",
			"creator_name": "Demo Maker", "region": "us-west", "region_label": "US West", "server_id": "demo-us"}))

		b.get("/api/ranking/describe")
		ranking := map[string]any{"default": map[string]any{"preset": "elo_upset_rule"}}
		if r := b.post("/api/ranking/check", map[string]any{"server": "", "ranking": ranking, "ranked_rules": rules}); r["ok"] != true {
			t.Fatalf("ranking check: %s", pretty(r))
		}
		must("ranking", step("ranking", map[string]any{"check": false, "ranking": ranking, "ranked_rules": rules}))

		must("public check", step("public", map[string]any{"check": true, "public": pub(creatorHost)}))
		must("public", step("public", map[string]any{"check": false, "public": pub(creatorHost)}))

		b.get("/api/ports?server=")
		must("ports", step("ports", map[string]any{"check": false, "relay": true, "ports": testPorts}))

		r := must("start", step("start", map[string]any{"check": false}))
		for _, id := range []string{"postgres", "nakama", "caddy", "certificate"} {
			if c := findCheck(r, id); c == nil || c["ok"] != true {
				t.Fatalf("start: check %s: %s", id, pretty(r))
			}
		}
		must("start check", step("start", map[string]any{"check": true}))

		ar := b.post("/api/autostart", map[string]any{"enable": true})
		if ar["ok"] != true {
			t.Fatalf("autostart on: %s", pretty(ar))
		}
		must("autostart", step("autostart", map[string]any{"check": false, "autostart": false}))

		kr := b.post("/api/key/setup", map[string]any{"passphrase": rootPass, "recovery_passphrase": "liveui recovery passphrase",
			"keep_root": true, "recovery_skip": false, "recovery_skip_understood": false})
		if kr["ok"] != true {
			t.Fatalf("key setup: %s", pretty(kr))
		}
		kd, _ := kr["data"].(map[string]any)
		if kd["root_file"] == nil || kd["recovery_file"] == nil || kd["fingerprint"] == nil {
			t.Fatalf("key setup data: %v", kd)
		}
		must("keys", step("keys", map[string]any{"check": false, "recovery_key": map[string]any{"saved": true, "skip": false, "skip_understood": false}}))

		b.post("/api/publish", map[string]any{})
		if wp := b.post("/api/game/write-profile", map[string]any{"dir": gameDir, "server": server}); wp["ok"] != true {
			t.Fatalf("write-profile: %s", pretty(wp))
		}
		// gameFilesStep offers "Add the missing items" only for items the report lists as missing.
		rep0, _ := b.post("/api/game/inspect", map[string]any{"dir": gameDir})["report"].(map[string]any)
		items, _ := rep0["MenuItems"].(map[string]any)
		var missing []string
		for k, v := range items {
			if v != true {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			b.post("/api/game/add-menu-items", map[string]any{"dir": gameDir, "items": missing})
		}
		must("profile", step("profile", map[string]any{"check": false, "write_game_profile": false, "add_menu_items": false, "write_local_profile": false}))
		must("zip check", step("zip", map[string]any{"check": true, "zip": map[string]any{"platforms": []string{"linux"}, "android_apk": ""}}))
		zr := must("zip", step("zip", map[string]any{"check": false, "zip": map[string]any{"platforms": []string{"linux"}, "android_apk": ""}}))
		if files, _ := zr["data"].(map[string]any)["files"].([]any); len(files) == 0 {
			t.Fatalf("zip: %s", pretty(zr))
		}
	}
	fingerprint := b.state().str("creator.fingerprint")
	if len(fingerprint) < 19 {
		t.Fatalf("fingerprint %q", fingerprint)
	}
	st = b.state()
	if st.str("wizard.step") != "zip" || !st.boolean("roles.creator") || !st.boolean("roles.creator_keys") {
		t.Fatalf("after the creator wizard: %s", pretty(st))
	}

	// ---- Dashboard (dashboard.js) ----
	for _, comp := range []string{"supervisor", "postgres", "nakama", "caddy", "relay"} {
		b.get("/api/servers/" + server + "/logs?component=" + comp + "&n=500")
	}
	set := b.get("/api/servers/" + server + "/settings")
	if set["game"] != "demo" {
		t.Fatalf("settings: %v", set)
	}
	if cp := b.post("/api/servers/"+server+"/console-password", map[string]any{}); cp["password"] == "" {
		t.Fatalf("console password: %v", cp != nil)
	}
	sv := b.post("/api/ranking/save", map[string]any{"server": server, "ranking": map[string]any{"default": map[string]any{"preset": "elo_upset_rule", "levels": map[string]any{"label": "Power level", "start": 9001, "top": 1000000000}}},
		"ranked_rules": rules, "publish": true})
	if sv["ok"] != true {
		t.Fatalf("ranking save: %v", sv)
	}
	if bk := b.post("/api/servers/"+server+"/backup", map[string]any{}); bk["path"] == nil {
		t.Fatalf("backup: %v", bk)
	}
	b.post("/api/servers/"+server+"/restart", map[string]any{})
	waitRunning(t, b, server, true)
	if pc := b.get("/api/ports?server=" + server + "&check=1"); findCheck(pc, "nakama") == nil {
		t.Fatalf("ports check: %s", pretty(pc))
	}
	b.get("/api/key")
	if d := b.post("/api/key/delegate", map[string]any{"passphrase": rootPass}); d["ok"] != true {
		t.Fatalf("delegate: %v", d)
	}
	b.post("/api/settings", map[string]any{"wake_lock": true, "update_check": false, "ui_port": uiPort})
	if code := b.raw("POST", "/api/settings", map[string]any{"ui_port": 80}, nil); code != http.StatusBadRequest {
		t.Fatalf("ui_port 80: %d, want 400", code)
	}
	b.post("/api/ports/upnp", map[string]any{"enable": false})
	b.post("/api/autostart", map[string]any{"enable": false})
	b.get("/api/fs/list?path=" + scratch)

	// ---- Regional hosts: an invite ----
	inv := b.post("/api/invites", map[string]any{"server": server, "region": "eu", "label": "Europe", "lock_region": true, "note": "liveui", "days": 14})
	code, _ := inv["code"].(string)
	if !strings.HasPrefix(code, "IKH1-INV-") || inv["fingerprint"] != fingerprint {
		t.Fatalf("invite: %v", inv)
	}
	b.get("/api/invites")
	b.get("/api/hosts")

	// This test owns one port set, so the creator's server stops before the volunteer's
	// starts. Caddy keeps serving the creator's signed list.
	b.post("/api/servers/"+server+"/stop", map[string]any{})
	waitRunning(t, b, server, false)

	// ---- The volunteer's join flow (wizard.js FLOWS.join), on this computer ----
	b.flow = "join"
	prefix := fingerprint[:14]
	if code := b.raw("POST", "/api/join/parse", map[string]any{"code": code, "fingerprint_prefix": "AAAA-AAAA-AAAA"}, nil); code != http.StatusBadRequest {
		t.Fatalf("a wrong fingerprint: %d, want 400", code)
	}
	sum := b.post("/api/join/parse", map[string]any{"code": code, "fingerprint_prefix": prefix})
	if sum["official"] != true {
		t.Fatalf("invite summary: %s", pretty(sum))
	}
	must("invite", step("invite", map[string]any{"check": false, "invite": code, "fingerprint": prefix, "accept_custom_modules": false}))
	if s := b.state(); s.str("wizard.join.title") != "Demo Fighters Online" {
		t.Fatalf("wizard.join: %v", s.get("wizard"))
	}
	must("join computer", step("computer", map[string]any{"check": false, "wan_ip": ""}))
	must("join programs", step("programs", map[string]any{"check": false}))
	must("server", step("server", map[string]any{"check": false, "region": "eu", "region_label": "Europe", "server_id": "demo-eu",
		"server_name": "Demo Fighters Online (Europe)", "operator": "Tester"}))
	must("join public", step("public", map[string]any{"check": false, "public": pub(volunteerHost)}))
	must("join ports", step("ports", map[string]any{"check": false, "relay": true, "ports": testPorts}))
	must("join start", step("start", map[string]any{"check": false}))
	// The join setup again from the same invite updates the server instead of failing.
	if js := b.post("/api/join/setup", map[string]any{"code": code, "fingerprint_prefix": prefix, "server_id": "demo-eu", "region": "eu",
		"region_label": "Europe", "server_name": "Demo Fighters Online (Europe)", "operator": "Tester",
		"public_host": volunteerHost, "public_port": httpsPort}); js["server"] == nil {
		t.Fatalf("join setup again: %v", js)
	}
	must("join autostart", step("autostart", map[string]any{"check": false, "autostart": false}))
	if r := step("reply", map[string]any{"check": true, "publish_consent": false}); r["ok"] == true {
		t.Fatalf("reply without consent passed: %s", pretty(r))
	}
	if r := must("reply check", step("reply", map[string]any{"check": true, "publish_consent": true})); r["data"] != nil {
		t.Fatalf("a check made a reply code: %s", pretty(r))
	}
	rr := must("reply", step("reply", map[string]any{"check": false, "publish_consent": true}))
	reply, _ := rr["data"].(map[string]any)["code"].(string)
	if !strings.HasPrefix(reply, "IKH1-REP-") {
		t.Fatalf("reply: %s", pretty(rr))
	}
	if again := b.get("/api/join/reply?server=demo-eu"); again["code"] == "" {
		t.Fatalf("reply again: %v", again)
	}

	// ---- The creator approves (regional.js) ----
	rep := b.post("/api/approve/check", map[string]any{"code": reply})
	if rep["ok"] != true {
		t.Fatalf("approval report: %s", pretty(rep))
	}
	if acc := b.post("/api/approve/accept", map[string]any{"code": reply, "allow_names": false}); acc["seq"] == nil {
		t.Fatalf("accept: %v", acc)
	}
	hosts := b.getList("/api/hosts")
	if len(hosts) != 2 {
		t.Fatalf("hosts: %v", hosts)
	}
	b.post("/api/hosts/demo-eu/pause", map[string]any{})
	b.post("/api/hosts/demo-eu/resume", map[string]any{})
	b.get("/api/settings/pending?server=demo-eu")
	if code := b.raw("POST", "/api/join/replace-creator", map[string]any{"server": "demo-eu", "code": code, "fingerprint": "AAAA-AAAA-AAAA-AAAA", "confirm": "REPLACE"}, nil); code != http.StatusBadRequest {
		t.Fatalf("replace-creator with a wrong fingerprint: %d, want 400", code)
	}
	// The dashboard's volunteer card reads creator_link.fingerprint and the mirror state (its
	// job fetches the creator's list every 15 minutes, so Listed comes later).
	found := false
	for _, x := range b.state().list("servers") {
		m, _ := x.(map[string]any)
		cfg, _ := m["config"].(map[string]any)
		if cfg["id"] != "demo-eu" {
			continue
		}
		found = true
		if cl, _ := cfg["creator_link"].(map[string]any); cl["fingerprint"] != fingerprint {
			t.Errorf("creator_link.fingerprint = %v, want %s", cl["fingerprint"], fingerprint)
		}
		if mir, _ := m["mirror"].(map[string]any); mir == nil || mir["v"] == nil {
			t.Errorf("no mirror state for the volunteer: %v", m["mirror"])
		}
	}
	if !found {
		t.Errorf("the volunteer's server is not in the state")
	}

	if n := events.count("log"); n == 0 {
		t.Errorf("no log events on the stream")
	}
	if n := events.count("status"); n == 0 {
		t.Errorf("no status events on the stream")
	}

	// Optional: a browser check of every page against this state (a script that opens the
	// launch link in a headless browser and reports script errors; not part of the repo).
	if script := os.Getenv("IKEMEN_LIVEUI_BROWSER_SCRIPT"); script != "" {
		c := exec.Command(bin, "--data", root, "open", "--print")
		c.Env = env
		link, err := c.Output()
		if err != nil {
			t.Fatalf("open --print: %v", err)
		}
		pages := []string{"#/", "#/start", "#/dashboard", "#/server/demo-us", "#/server/demo-us/logs", "#/server/demo-us/ranking",
			"#/server/demo-us/ports", "#/server/demo-eu", "#/server/demo-eu/reply", "#/server/demo-eu/pending", "#/server/demo-eu/ports",
			"#/regional/hosts", "#/regional/invite", "#/regional/approve", "#/regional/invites", "#/keys", "#/programs", "#/settings"}
		for flow, steps := range map[string]int{"creator": 12, "external": 8, "join": 9} {
			for i := 1; i <= steps; i++ {
				pages = append(pages, "#/"+flow+"/"+strconv.Itoa(i))
			}
		}
		out := os.Getenv("IKEMEN_LIVEUI_BROWSER_OUT")
		if out == "" {
			out = filepath.Join(scratch, "browser")
		}
		cmd := exec.Command("node", append([]string{script, strings.TrimSpace(string(link)), out}, pages...)...)
		res, err := cmd.CombinedOutput()
		t.Logf("browser check (%v):\n%s", err, res)
	}

	b.post("/api/quit", map[string]any{})
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatalf("quit did not stop the supervisor")
	}
}

type browser struct {
	t      *testing.T
	c      *http.Client
	base   string
	flow   string
	secret string // the session's secret from /launch's #s= (api.js keeps it in sessionStorage)
}

func newBrowser(t *testing.T, port int) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, c: &http.Client{Jar: jar, Timeout: 30 * time.Minute}, base: "http://127.0.0.1:" + strconv.Itoa(port)}
}

// raw sends a request as the page's fetch does and returns the status.
func (b *browser) raw(method, path string, body any, hdr map[string]string) int {
	code, _ := b.do(method, path, body, hdr)
	return code
}

func (b *browser) do(method, path string, body any, hdr map[string]string) (int, []byte) {
	b.t.Helper()
	var rd io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, b.base+path, rd)
	req.Header.Set("X-Ikemen-Host", "1")
	req.Header.Set("X-Ikemen-Session", b.secret)
	if method != "GET" {
		req.Header.Set("Origin", b.base) // a same-origin POST carries the Origin
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (b *browser) call(method, path string, body any) any {
	b.t.Helper()
	code, out := b.do(method, path, body, nil)
	if code != 200 {
		b.t.Fatalf("%s %s: %d %s", method, path, code, out)
	}
	var v any
	if err := json.Unmarshal(out, &v); err != nil {
		b.t.Fatalf("%s %s: not JSON: %s", method, path, out)
	}
	return v
}

func (b *browser) get(path string) map[string]any {
	b.t.Helper()
	m, _ := b.call("GET", path, nil).(map[string]any)
	return m
}

func (b *browser) getList(path string) []any {
	b.t.Helper()
	l, _ := b.call("GET", path, nil).([]any)
	return l
}

func (b *browser) post(path string, body any) map[string]any {
	b.t.Helper()
	m, _ := b.call("POST", path, body).(map[string]any)
	return m
}

type jsonMap map[string]any

func (b *browser) state() jsonMap { return jsonMap(b.get("/api/state")) }

func (m jsonMap) get(path string) any {
	var v any = map[string]any(m)
	for _, k := range strings.Split(path, ".") {
		mm, _ := v.(map[string]any)
		v = mm[k]
	}
	return v
}
func (m jsonMap) str(path string) string { s, _ := m.get(path).(string); return s }
func (m jsonMap) boolean(path string) bool {
	v, _ := m.get(path).(bool)
	return v
}
func (m jsonMap) list(path string) []any { l, _ := m.get(path).([]any); return l }

func findCheck(r map[string]any, id string) map[string]any {
	l, _ := r["checks"].([]any)
	for _, x := range l {
		if c, _ := x.(map[string]any); c["id"] == id {
			return c
		}
	}
	return nil
}

func pretty(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// waitRunning waits until a server's Nakama runs (or stops).
func waitRunning(t *testing.T, b *browser, id string, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		for _, x := range b.state().list("servers") {
			m, _ := x.(map[string]any)
			cfg, _ := m["config"].(map[string]any)
			if cfg["id"] != id {
				continue
			}
			st, _ := m["status"].(map[string]any)
			comps, _ := st["Components"].(map[string]any)
			if (comps["nakama"] == "running") == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server %s: nakama running = %v not reached", id, !want)
		}
		time.Sleep(time.Second)
	}
}

type eventLog struct {
	mu    sync.Mutex
	types map[string]int
}

func (e *eventLog) count(typ string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.types[typ]
}

// events reads GET /api/events as api.js does: fetch with X-Ikemen-Host and no Origin (Chrome
// sends none on a same-origin GET), so the server relies on Sec-Fetch-Site.
func (b *browser) events(t *testing.T) *eventLog {
	log := &eventLog{types: map[string]int{}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", b.base+"/api/events", nil)
	req.Header.Set("X-Ikemen-Host", "1")
	req.Header.Set("X-Ikemen-Session", b.secret)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept", "text/event-stream")
	c := &http.Client{Jar: b.c.Jar}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			if typ, ok := strings.CutPrefix(sc.Text(), "event:"); ok {
				log.mu.Lock()
				log.types[strings.TrimSpace(typ)]++
				log.mu.Unlock()
			}
		}
	}()
	return log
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

var productionPorts = []int{80, 443, 7348, 7349, 7350, 7351, 7358, 7359, 7360, 7361, 7362, 8080, 8443}

// prodListeners snapshots the sockets on the production ports, which must not change.
func prodListeners(t *testing.T) string {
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
		i := strings.LastIndex(f[4], ":")
		p, err := strconv.Atoi(f[4][i+1:])
		if i < 0 || err != nil {
			continue
		}
		for _, pp := range productionPorts {
			if p == pp {
				keep = append(keep, f[0]+" "+f[4])
			}
		}
	}
	sort.Strings(keep)
	return strings.Join(keep, "\n")
}

func processesUnder(dir string) []string {
	var out []string
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		if err == nil && strings.HasPrefix(exe, dir+string(filepath.Separator)) {
			out = append(out, fmt.Sprintf("%s %s", e.Name(), exe))
		}
	}
	return out
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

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
