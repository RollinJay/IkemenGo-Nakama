//go:build !windows && !linux

package supervisor

// checkListenerOwner: no check here (macOS; see listener.go).
func checkListenerOwner(port, pid int) error { return nil }
