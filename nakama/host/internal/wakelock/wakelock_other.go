//go:build !linux && !darwin && !windows

package wakelock

func newHolder() holder { return nil }
