//go:build !windows && !android

package main

import "os"

// localZone is the device's IANA zone name (Linux, macOS, iOS): TZ, then
// /etc/timezone, then the /etc/localtime link. The bool is false: not a
// Windows key.
func localZone() (string, bool) {
	return readZone(os.LookupEnv, os.ReadFile, os.Readlink), false
}
