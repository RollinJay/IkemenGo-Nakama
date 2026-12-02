package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// caddyUpSup is the fake supervisor with Caddy running.
type caddyUpSup struct{ *fakeSup }

func (c caddyUpSup) MachineStatus() (map[supervisor.Component]supervisor.State, map[supervisor.Component]string) {
	return map[supervisor.Component]supervisor.State{supervisor.Caddy: supervisor.Running}, nil
}

// updSup is the fake supervisor with the real one's optional calls: it reports a restart
// (the server ran with older settings) and counts the reloads.
type updSup struct {
	*fakeSup
	updated, machine, caddyReloads int
}

func (u *updSup) StartUpdated(ctx context.Context, id string) (bool, error) {
	u.updated++
	u.rec("updated " + id)
	return true, nil
}
func (u *updSup) ReloadMachine() error { u.machine++; return nil }
func (u *updSup) ReloadCaddy() error   { u.caddyReloads++; return nil }

func findCheck(r StepResult, id string) *Check {
	for i := range r.Checks {
		if r.Checks[i].ID == id {
			return &r.Checks[i]
		}
	}
	return nil
}

// Going through the creator wizard again while the server runs restarts it with the new
// settings (not a plain start that keeps the old ones) and regenerates Caddy; the Public name
// and Ports steps make the running supervisor pick up the relay, DuckDNS and Caddy changes.
func TestStartStepAppliesNewSettings(t *testing.T) {
	e := newEnv(t, true)
	u := &updSup{fakeSup: e.sup}
	e.srv.cfg.Sup = u
	creatorSetup(t, e)
	if u.updated != 1 {
		t.Fatalf("StartUpdated called %d times; calls %v", u.updated, e.sup.calls)
	}
	for _, c := range e.sup.calls {
		if strings.HasPrefix(c, "start ") {
			t.Fatalf("a plain start was used: %v", e.sup.calls)
		}
	}
	if u.machine < 2 {
		t.Errorf("ReloadMachine called %d times (public and ports steps)", u.machine)
	}
	if u.caddyReloads < 3 {
		t.Errorf("ReloadCaddy called %d times (public, ports and start steps)", u.caddyReloads)
	}
	ws, _ := e.srv.loadWizard()
	r := e.step("start", map[string]any{"flow": "creator", "game_dir": ws.Answers.GameDir, "game": "demo",
		"build": "DemoOnline2", "title": "Demo Fighters Online", "creator_name": "Demo Maker", "region": "us-west",
		"public": map[string]any{"kind": "test", "host": "creator.ikemen.test", "port": 18443},
		"ports":  map[string]any{"nakama_api": 17350, "postgres": 54399, "caddy_https": 18443}})
	if c := findCheck(r, "restart"); c == nil || !c.OK {
		t.Fatalf("no restart line: %+v", r.Checks)
	}
}

// On a VPS, Caddy keeps port 443: a port this user may not bind yet gives the admin commands
// instead of a silent move to 8443, and a port another program holds stops the step.
func TestChooseCaddyPortVPS(t *testing.T) {
	e := newEnv(t, false)
	orig := probePort
	t.Cleanup(func() { probePort = orig })
	for _, tc := range []struct {
		probe  string
		ok     bool
		check  string
		failed bool
	}{
		{portIsFree, true, "", false},
		{portIsDenied, true, "caddy_port_admin", false},
		{portIsBusy, false, "caddy_port", true},
	} {
		probePort = func(p int) string {
			if p != 443 {
				t.Fatalf("probed %d", p)
			}
			return tc.probe
		}
		host := store.DefaultHostConfig()
		host.Caddy.HTTPSPort = 8443 // an earlier fallback
		var r StepResult
		ok := e.srv.chooseCaddyPort(true, 0, &host, &r)
		if ok != tc.ok || host.Caddy.HTTPSPort != 443 {
			t.Errorf("%s: ok %v, port %d", tc.probe, ok, host.Caddy.HTTPSPort)
		}
		if tc.check == "" {
			if len(r.Checks) != 0 {
				t.Errorf("%s: %+v", tc.probe, r.Checks)
			}
			continue
		}
		c := findCheck(r, tc.check)
		if c == nil || c.OK == tc.failed || (!tc.failed && !c.Warn) {
			t.Errorf("%s: %+v", tc.probe, r.Checks)
		}
	}
	// Our own Caddy already on 443 is not probed; one still on an earlier 8443 does not
	// excuse a 443 held by another program.
	live := newEnv(t, true)
	live.srv.cfg.Sup = caddyUpSup{live.sup}
	probed := 0
	probePort = func(int) string { probed++; return portIsBusy }
	for _, was := range []int{443, 8443} {
		host := store.DefaultHostConfig()
		host.Caddy.HTTPSPort = was
		var r StepResult
		ok := live.srv.chooseCaddyPort(true, 0, &host, &r)
		if ok != (was == 443) || host.Caddy.HTTPSPort != 443 {
			t.Errorf("caddy running on %d: ok %v, port %d, %+v", was, ok, host.Caddy.HTTPSPort, r.Checks)
		}
	}
	if probed != 1 {
		t.Errorf("443 probed %d times", probed)
	}
	// A home computer whose port is taken still moves to a free one; a typed port wins.
	probePort = func(int) string { return portIsBusy }
	host := store.DefaultHostConfig()
	var r StepResult
	if !e.srv.chooseCaddyPort(false, 18444, &host, &r) || host.Caddy.HTTPSPort != 18444 {
		t.Fatalf("typed port: %d %+v", host.Caddy.HTTPSPort, r.Checks)
	}
}

// Leaving the VPS choice puts Caddy back on its usual port (the router forwards 443 to it).
func TestPublicStepLeavesVPSPort(t *testing.T) {
	e := newEnv(t, false)
	h, _ := e.st.LoadHost()
	h.Caddy.HTTPSPort = 443
	t.Setenv("IKEMEN_HOST_TEST", "") // only outside test mode can host.json hold 443
	if err := e.st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IKEMEN_HOST_TEST", "1")
	r := e.step("public", map[string]any{"flow": "creator",
		"public": map[string]any{"kind": "test", "host": "creator.ikemen.test", "port": 18443}})
	mustOK(t, "public", r)
	h, _ = e.st.LoadHost()
	if want := store.DefaultHostConfig().Caddy.HTTPSPort; h.Caddy.HTTPSPort != want {
		t.Fatalf("Caddy port %d, want %d", h.Caddy.HTTPSPort, want)
	}
}

// The alternate port needs a Caddy with the DuckDNS add-on; the stock Caddy is refused with
// advice instead of a Caddyfile that takes every server on the computer offline.
func TestAltPortNeedsDuckDNSCaddy(t *testing.T) {
	e := newEnv(t, false)
	orig := caddyHasDuckDNS
	t.Cleanup(func() { caddyHasDuckDNS = orig })
	answers := func() map[string]any {
		return map[string]any{"flow": "creator", "token": "0123abcd-4567-89ef-0123-456789abcdef",
			"public": map[string]any{"kind": "duckdns", "name": "mygame", "alt_port": true, "port": 18445}}
	}
	caddyHasDuckDNS = func(string) (bool, error) { return false, nil }
	r := e.step("public", answers())
	if c := findCheck(r, "alt_port"); r.OK || c == nil || c.OK || !strings.Contains(c.Detail, "programs use caddy") {
		t.Fatalf("stock Caddy: %+v", r.Checks)
	}
	if h, _ := e.st.LoadHost(); h.Caddy.ACME == caddy.ACMEDNSDuckDNS {
		t.Fatal("the DNS-01 path was saved with a Caddy that cannot run it")
	}
	caddyHasDuckDNS = func(string) (bool, error) { return true, nil }
	r = e.step("public", answers())
	mustOK(t, "public", r)
	if h, _ := e.st.LoadHost(); h.Caddy.ACME != caddy.ACMEDNSDuckDNS {
		t.Fatalf("ACME %q", h.Caddy.ACME)
	}
}

// Turning autostart on says plainly that this window still runs the server until the next
// login, so closing it (or the SSH session) takes the server offline.
func TestAutostartSaysUntilNextLogin(t *testing.T) {
	e := newEnv(t, false)
	code, m := e.do("POST", "/api/autostart", map[string]any{"enable": true})
	if code != 200 || m["ok"] != true {
		t.Fatalf("autostart: %d %v", code, m)
	}
	var r StepResult
	b, _ := json.Marshal(m)
	json.Unmarshal(b, &r)
	c := findCheck(r, "autostart_now")
	if c == nil || !c.Warn || !strings.Contains(c.Detail, "run --background") {
		t.Fatalf("checks: %+v", r.Checks)
	}
	// The background copy itself has no window to close: no such advice there.
	e.srv.cfg.Background = true
	code, m = e.do("POST", "/api/autostart", map[string]any{"enable": true})
	b, _ = json.Marshal(m)
	r = StepResult{}
	json.Unmarshal(b, &r)
	if code != 200 || findCheck(r, "autostart") == nil || findCheck(r, "autostart_now") != nil {
		t.Fatalf("background: %d %+v", code, r.Checks)
	}
}
