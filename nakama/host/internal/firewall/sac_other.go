//go:build !windows

package firewall

func readSAC() (SACState, error) { return SACNotPresent, nil }
