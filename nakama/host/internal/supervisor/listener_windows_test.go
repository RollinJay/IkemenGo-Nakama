package supervisor

import (
	"net"
	"os"
	"testing"
)

// TestCheckListenerOwner reads the real TCP tables: this test's own listener passes, and a
// pid that is not the listener's is refused.
func TestCheckListenerOwner(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if err := checkListenerOwner(port, os.Getpid()); err != nil {
		t.Fatalf("own listener: %v", err)
	}
	if err := checkListenerOwner(port, os.Getpid()+4); err == nil {
		t.Fatal("a listener of another pid passed")
	}
	l6, err := net.Listen("tcp", ":0") // dual-stack: in the IPv6 table
	if err != nil {
		t.Fatal(err)
	}
	defer l6.Close()
	if err := checkListenerOwner(l6.Addr().(*net.TCPAddr).Port, os.Getpid()); err != nil {
		t.Fatalf("own wildcard listener: %v", err)
	}
}
