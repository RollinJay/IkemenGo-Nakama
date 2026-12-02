//go:build windows

package api

import (
	"golang.org/x/sys/windows"
)

// diskFree is the space the current user may still write under path.
func diskFree(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, err
	}
	return free, nil
}

// isAdmin reports an elevated (administrator) process; the wizard warns about it.
func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }
