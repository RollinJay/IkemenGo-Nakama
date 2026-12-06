//go:build android

package main

/*
#include <sys/system_properties.h>

// ikemen_timezone is the persist.sys.timezone property ("" when unset).
// Called once (localRegionGuess), so the static buffer is enough.
static const char* ikemen_timezone(void) {
	static char value[PROP_VALUE_MAX];
	if (__system_property_get("persist.sys.timezone", value) <= 0) {
		return "";
	}
	return value;
}
*/
import "C"

// localZone is the phone's IANA zone name, from the persist.sys.timezone
// system property: time.Local is UTC on Android and TZ is unset. The bool
// is false: not a Windows key.
func localZone() (string, bool) {
	return C.GoString(C.ikemen_timezone()), false
}
