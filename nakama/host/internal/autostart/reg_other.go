//go:build !windows

package autostart

// realRegistry exists on Windows only.
type realRegistry struct{}

func (realRegistry) setRun(string, string) error         { return ErrUnsupported }
func (realRegistry) deleteRun(string) error              { return nil }
func (realRegistry) getRun(string) (string, bool, error) { return "", false, nil }
