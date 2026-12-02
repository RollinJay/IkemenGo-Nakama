package store

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestFreeServerPortsSkipsBusyBlocks(t *testing.T) {
	ps := portSearch{apiStart: 30350, apiStep: 10, pgStart: 30500, pgStep: 1}
	tests := []struct {
		name    string
		busy    []int
		taken   []int
		api, pg int
	}{
		{"all free", nil, nil, 30350, 30500},
		{"console port busy", []int{30351}, nil, 30360, 30500},
		{"grpc console busy", []int{30348}, nil, 30360, 30500},
		{"two blocks busy", []int{30349, 30358}, nil, 30370, 30500},
		{"stopped server's ports", nil, []int{30350, 30500}, 30360, 30501},
		{"pg busy", []int{30500, 30501}, nil, 30350, 30502},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			busy := map[int]bool{}
			for _, p := range tc.busy {
				busy[p] = true
			}
			taken := map[int]bool{}
			for _, p := range tc.taken {
				taken[p] = true
			}
			api, pg, err := freeServerPorts(ps, taken, func(p int) bool { return !busy[p] })
			if err != nil || api != tc.api || pg != tc.pg {
				t.Fatalf("got %d %d %v, want %d %d", api, pg, err, tc.api, tc.pg)
			}
		})
	}
	if _, _, err := freeServerPorts(ps, nil, func(int) bool { return false }); err == nil {
		t.Fatal("no free port: no error")
	}
}

func TestFreeServerPortsUsesStoredServers(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "") // checks the production defaults; nothing is bound
	s := openTemp(t)
	c := ServerConfig{ID: "one", Role: RoleCreator}
	c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres = 30350, 30351, 30500
	if err := s.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	taken, err := s.takenPorts()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []int{30348, 30349, 30350, 30351, 30500, 7380, 8443, 17360} {
		if !taken[p] {
			t.Errorf("port %d not counted as taken", p)
		}
	}
}

// listenBusy returns a port the OS just handed out (in the ephemeral range, never a production
// port) and keeps it busy until the test ends.
func listenBusy(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestPortFreeAndCaddyFallback(t *testing.T) {
	busy := listenBusy(t)
	if portFree(busy) {
		t.Fatal("a port held on 127.0.0.1 reported free")
	}
	// Caddy: the first choice is busy, so the next free port from caddyNext is taken.
	ps := portSearch{caddyFirst: busy, caddyNext: busy}
	got, err := freeCaddyPort(ps, portFree)
	if err != nil || got == busy || got < busy {
		t.Fatalf("freeCaddyPort = %d %v (busy %d)", got, err, busy)
	}
	if !portFree(got) {
		t.Fatalf("chosen port %s not free", strconv.Itoa(got))
	}
	ps = portSearch{caddyFirst: got, caddyNext: got + 1}
	if p, _ := freeCaddyPort(ps, portFree); p != got {
		t.Fatalf("free first choice not used: %d", p)
	}
}

func TestInboxPort(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "")
	c := DefaultHostConfig()
	if c.InboxPort != 7381 || CheckInboxPort(c) != nil {
		t.Fatalf("default inbox port %d: %v", c.InboxPort, CheckInboxPort(c))
	}
	t.Setenv("IKEMEN_HOST_TEST", "1")
	c = DefaultHostConfig()
	if c.InboxPort != 17381 || CheckInboxPort(c) != nil {
		t.Fatalf("test inbox port %d: %v", c.InboxPort, CheckInboxPort(c))
	}
	for _, p := range []int{0, 80, 443, 1023, 7348, 7350, 7362, 8080, 8443, 70000, c.UIPort, c.Caddy.HTTPSPort, c.Caddy.HTTPPort, c.Relay.Port} {
		bad := c
		bad.InboxPort = p
		if CheckInboxPort(bad) == nil {
			t.Errorf("inbox port %d accepted", p)
		}
	}

	// host.json without the field (written before host codes) gets the default; SaveHost
	// refuses a bad one.
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := os.WriteFile(s.Path("host.json"), []byte(`{"version":1,"ui_port":17380}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := s.LoadHost()
	if err != nil || h.InboxPort != 17381 {
		t.Fatalf("old host.json: %d %v", h.InboxPort, err)
	}
	h.InboxPort = h.UIPort
	if err := s.SaveHost(h); err == nil {
		t.Fatal("SaveHost accepted the UI port as the inbox port")
	}
}
