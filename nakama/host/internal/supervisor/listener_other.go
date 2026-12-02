//go:build !windows

package supervisor

// checkListenerOwner is only needed on Windows (see listener.go).
func checkListenerOwner(port, pid int) error { return nil }
