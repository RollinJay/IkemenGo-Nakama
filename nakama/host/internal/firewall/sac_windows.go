//go:build windows

package firewall

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

func readSAC() (SACState, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\CI\Policy`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return SACNotPresent, nil
	}
	if err != nil {
		return SACUnknown, err
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("VerifiedAndReputablePolicyState")
	if errors.Is(err, registry.ErrNotExist) {
		return sacFromValue(0, false), nil
	}
	if err != nil {
		return SACUnknown, err
	}
	return sacFromValue(v, true), nil
}
