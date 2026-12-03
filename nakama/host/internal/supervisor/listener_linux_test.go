package supervisor

import (
	"net"
	"os"
	"testing"
)

// This user's own listener passes the Linux check.
func TestCheckListenerOwnerLinux(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := checkListenerOwner(ln.Addr().(*net.TCPAddr).Port, os.Getpid()); err != nil {
		t.Fatal(err)
	}
}
