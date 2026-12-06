//go:build windows

package main

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// localZone is the Windows time zone key (such as "Pacific Standard
// Time"; never localized) from the registry. The bool is true: a Windows
// key, not an IANA name.
func localZone() (string, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, registry.QUERY_VALUE)
	if err != nil {
		return "", true
	}
	defer k.Close()
	name, _, err := k.GetStringValue("TimeZoneKeyName")
	if err != nil {
		return "", true
	}
	// Some Windows versions pad the value with NULs.
	return strings.TrimSpace(strings.TrimRight(name, "\x00")), true
}
