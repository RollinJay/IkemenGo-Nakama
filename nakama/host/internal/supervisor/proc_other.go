//go:build !linux && !darwin && !windows

package supervisor

import (
	"errors"
	"os"
	"os/exec"
)

func setProcAttrs(*exec.Cmd, Component)     {}
func interrupt(p *os.Process) error         { return p.Signal(os.Interrupt) }
func attachToJob(*os.Process) error         { return nil }
func alive(int) bool                        { return false }
func pathEqual(a, b string) bool            { return a == b }
func exePath(int) (string, error)           { return "", errors.ErrUnsupported }
func endStale(int, bool)                    {}
func watchPID(int) (<-chan struct{}, error) { return nil, errNotChild }
