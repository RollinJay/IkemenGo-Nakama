package relay

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	udprelay "github.com/ikemen-engine/Ikemen-GO/nakama/udp-relay/relay"
)

const secret = "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"

func exchange(t *testing.T, to *net.UDPAddr, msg []byte) []byte {
	t.Helper()
	c, err := net.DialUDP("udp", nil, to)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	return buf[:n]
}

// TestRelayUsesTheSecret: a join with a token signed with the shared secret gets a cookie
// ('C'); one signed with another secret is refused ('E').
func TestRelayUsesTheSecret(t *testing.T) {
	r, err := Listen("127.0.0.1:0", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	session := udprelay.SessionID([]byte(secret), "match.node", "user-a", "user-b")
	exp := time.Now().Add(time.Minute).Unix()
	good := udprelay.Sign([]byte(secret), session, 0, exp)
	if ans := exchange(t, r.Addr(), append([]byte{udprelay.MsgJoin}, good...)); len(ans) == 0 || ans[0] != 'C' {
		t.Errorf("valid join answered %q", ans)
	}
	bad := udprelay.Sign([]byte(strings.Repeat("0", 64)), session, 0, exp)
	if ans := exchange(t, r.Addr(), append([]byte{udprelay.MsgJoin}, bad...)); len(ans) == 0 || ans[0] != 'E' {
		t.Errorf("forged join answered %q", ans)
	}
	if err := r.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	if _, err := Listen("127.0.0.1:0", "short"); err == nil {
		t.Error("short secret accepted")
	}
	if _, err := Start(0, secret); err == nil {
		t.Error("port 0 accepted")
	}
	c := Config(secret)
	if c.Idle != 60*time.Second || c.PacketsPerSecond != 500 || c.BytesPerSecond != 256*1024 || c.MaxSessions != 4096 {
		t.Errorf("config: %+v", c)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRun(t *testing.T) {
	// Find a free UDP port, then run on it.
	probe, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := probe.LocalAddr().(*net.UDPAddr).Port
	probe.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var log syncBuf
	done := make(chan error, 1)
	go func() { done <- Run(ctx, port, secret, &log, 0) }()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(log.String(), "listening") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out := log.String(); !strings.Contains(out, "listening") || !strings.Contains(out, "stopped") || strings.Contains(out, secret) {
		t.Errorf("log: %s", out)
	}
}
