package supervisor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	udprelay "github.com/ikemen-engine/Ikemen-GO/nakama/udp-relay/relay"
)

// fakeDuck answers DuckDNS updates without a network.
type fakeDuck struct {
	mu    sync.Mutex
	names []string
}

func (f *fakeDuck) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.names = append(f.names, r.URL.Query().Get("domains"))
	f.mu.Unlock()
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("OK\n192.0.2.7\n\nUPDATED")), Header: http.Header{}, Request: r}, nil
}

func (f *fakeDuck) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...)
}

// fakeRelay is a relay that binds nothing.
type fakeRelay struct{ done chan struct{} }

func (f *fakeRelay) Stats() udprelay.Stats { return udprelay.Stats{} }
func (f *fakeRelay) Done() <-chan struct{} { return f.done }
func (f *fakeRelay) Close() error          { return nil }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func machineState(s *Supervisor, c Component) (State, string) {
	st, errs := s.MachineStatus()
	return st[c], errs[c]
}

// ReloadMachine starts the DuckDNS updates for names saved after the supervisor started (a
// first-run setup), restarts them for new names, and starts, moves and stops the relay, without
// restarting the supervisor. No port is bound: the relay ports used are refused in test mode.
func TestReloadMachine(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	t.Setenv(DuckDNSURLEnv, "http://duckdns.invalid/update")
	duck := &fakeDuck{}
	ddnsClient = &http.Client{Transport: duck}
	t.Cleanup(func() { ddnsClient = nil })
	var relayMu sync.Mutex
	var relayPorts []int
	origRelay := relayStart
	relayStart = func(port int, secret string) (relayConn, error) {
		relayMu.Lock()
		relayPorts = append(relayPorts, port)
		relayMu.Unlock()
		return &fakeRelay{done: make(chan struct{})}, nil
	}
	t.Cleanup(func() { relayStart = origRelay })
	relayOn := func() []int {
		relayMu.Lock()
		defer relayMu.Unlock()
		return append([]int(nil), relayPorts...)
	}

	st := openStore(t)
	h := store.DefaultHostConfig()
	h.Relay.Enabled = false
	if err := st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	s := newSup(t, st, nil)
	if err := s.ReloadMachine(); err != nil { // not running: nothing to do
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- s.Run(ctx) }()
	waitFor(t, "Run", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.running
	})
	if st, _ := machineState(s, DDNS); st != Stopped {
		t.Fatalf("DDNS %s with no names", st)
	}

	// The Public name step saves a name and a token.
	if err := st.SetDuckDNSToken("0123abcd-4567-89ef-0123-456789abcdef"); err != nil {
		t.Fatal(err)
	}
	h.DuckDNS.Names = []string{"first-name"}
	st.SaveHost(h)
	if err := s.ReloadMachine(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the DuckDNS update", func() bool { return len(duck.seen()) == 1 })
	if st, _ := machineState(s, DDNS); st != Running {
		t.Fatalf("DDNS %s after the name was saved", st)
	}
	// Nothing changed: the updates keep running and are not started again.
	s.ReloadMachine()
	time.Sleep(50 * time.Millisecond)
	if n := len(duck.seen()); n != 1 {
		t.Fatalf("%d updates after a reload with the same names", n)
	}
	// A new name restarts them.
	h.DuckDNS.Names = []string{"second-name"}
	st.SaveHost(h)
	s.ReloadMachine()
	waitFor(t, "the update of the new name", func() bool {
		seen := duck.seen()
		return len(seen) == 2 && seen[1] == "second-name"
	})

	// The Ports step turns the relay on, then moves it.
	h.Relay.Enabled, h.Relay.Port = true, 17360
	st.SaveHost(h)
	s.ReloadMachine()
	waitFor(t, "the relay", func() bool { st, _ := machineState(s, Relay); return st == Running })
	h.Relay.Port = 17361
	st.SaveHost(h)
	s.ReloadMachine()
	waitFor(t, "the moved relay", func() bool { p := relayOn(); return len(p) == 2 && p[1] == 17361 })
	waitFor(t, "the moved relay to run", func() bool { st, _ := machineState(s, Relay); return st == Running })
	h.Relay.Enabled = false
	h.DuckDNS.Names = nil
	st.SaveHost(h)
	s.ReloadMachine()
	if st, _ := machineState(s, Relay); st != Stopped {
		t.Fatalf("relay %s after it was turned off", st)
	}
	waitFor(t, "DDNS to stop", func() bool { st, _ := machineState(s, DDNS); return st == Stopped })

	cancel()
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	// After Run, a reload starts nothing.
	h.DuckDNS.Names = []string{"third-name"}
	st.SaveHost(h)
	s.ReloadMachine()
	time.Sleep(50 * time.Millisecond)
	if n := len(duck.seen()); n != 2 {
		t.Fatalf("%d updates after Run ended", n)
	}
}

// A running server is restarted by StartUpdated only when what it was started from changed.
func TestStartInputs(t *testing.T) {
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, Enabled: true, PublicHost: "a.example.org", ServerKey: "k"}
	h := store.DefaultHostConfig()
	base := startInputs(c, []byte(`{"v":1}`), h)
	same := c
	same.Enabled, same.PendingSettings = false, "abc"
	if startInputs(same, []byte(`{"v":1}`), h) != base {
		t.Error("the enabled flag or a pending-settings note counted as a change")
	}
	host := c
	host.PublicHost = "b.example.org"
	h2 := h
	h2.Relay.Port++
	h3 := h
	h3.Relay.Enabled = !h.Relay.Enabled
	for name, got := range map[string]string{
		"public host": startInputs(host, []byte(`{"v":1}`), h),
		"settings":    startInputs(c, []byte(`{"v":2}`), h),
		"no settings": startInputs(c, nil, h),
		"relay port":  startInputs(c, []byte(`{"v":1}`), h2),
		"relay on":    startInputs(c, []byte(`{"v":1}`), h3),
	} {
		if got == base {
			t.Errorf("a change of the %s did not count", name)
		}
	}
}

// StartUpdated of a server that does not run is StartServer (here it fails at once: no programs).
func TestStartUpdatedNotRunning(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st := openStore(t)
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, Enabled: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}
	c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres = 17350, 17351, 54399
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	s := newSup(t, st, nil)
	restarted, err := s.StartUpdated(context.Background(), "mygame")
	if restarted || err == nil || !strings.Contains(err.Error(), "must be installed") {
		t.Fatalf("StartUpdated = %v, %v", restarted, err)
	}
	if _, err := s.StartUpdated(context.Background(), "../x"); err == nil {
		t.Fatal("an invalid id was accepted")
	}
}

// With the alternate port (DNS-01 through DuckDNS), ReloadCaddy refuses a Caddy without the
// DuckDNS module instead of starting one that rejects the whole Caddyfile.
func TestReloadCaddyNeedsDuckDNSModule(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "") // the DNS-01 Caddyfile is only written outside test mode
	st := openStore(t)
	h := store.DefaultHostConfig()
	h.Caddy.ACME = caddy.ACMEDNSDuckDNS
	h.Caddy.HTTPSPort, h.Caddy.HTTPPort = 18443, 18080
	h.Programs["caddy"] = store.ProgramRef{Version: "2.11.9", Path: "/nonexistent/caddy", Source: "existing"}
	if err := st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, Enabled: true, PublicHost: "mygame.duckdns.org",
		ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}
	c.Ports.NakamaAPI = 17350
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	asked := ""
	orig := caddyHasDuckDNS
	caddyHasDuckDNS = func(exe string) (bool, error) { asked = exe; return false, nil }
	t.Cleanup(func() { caddyHasDuckDNS = orig })
	s := newSup(t, st, nil)
	err := s.ReloadCaddy()
	if err == nil || err.Error() != NoDuckDNSCaddy {
		t.Fatalf("ReloadCaddy = %v", err)
	}
	if asked != "/nonexistent/caddy" {
		t.Errorf("asked %q", asked)
	}
	if st, e := machineState(s, Caddy); st != Failed || !strings.Contains(e, "DuckDNS add-on") {
		t.Errorf("caddy %s %q", st, e)
	}
}
