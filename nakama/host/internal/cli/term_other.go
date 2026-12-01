//go:build !linux && !darwin && !windows

package cli

import "os"

func isTerminal(f *os.File) bool { return false }

func withoutEcho(f *os.File, read func() (string, error)) (string, error) { return read() }
