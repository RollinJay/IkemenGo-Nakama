package regional

import (
	"os"
	"testing"
)

// plainLine: a creator's site's sentence is shown in the app and printed in a terminal
// (request-status): no control characters (C1 included), no bidi controls, valid UTF-8, cut
// on a character boundary.
func TestPlainLine(t *testing.T) {
	for in, want := range map[string]string{
		"ok":               "ok",
		"a\x1b[31mred\x07": "a [31mred",
		"c1\u009b31mx":     "c1 31mx",
		"rtl‮evil⁦":        "rtl evil",
		"line two":         "line two",
		"bad\xffutf8":      "badutf8",
		"  spaced  ":       "spaced",
		"ééééé":            "éé",
	} {
		max := 300
		if in == "ééééé" {
			max = 5
		}
		if got := plainLine(in, max); got != want {
			t.Errorf("plainLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// A pipe or device named as the servers.json is refused instead of blocking the read.
func TestServersJSONPathRegularOnly(t *testing.T) {
	if _, err := ServersJSONPath(os.DevNull); err == nil {
		t.Fatal("a device was accepted")
	}
}

// On Windows the game folder must be on a local drive: a UNC path would send the user's
// Windows login to whoever it names.
func TestGameFolderLocalDrive(t *testing.T) {
	for p, ok := range map[string]bool{`C:\Games\demo`: true, `d:/games`: true, `\\evil\share\servers.json`: false,
		`\\?\C:\x`: false, `\\.\pipe\x`: false, `C:`: false, `1:\x`: false} {
		if localDrivePath(p, "windows") != ok {
			t.Errorf("%q: want %v", p, ok)
		}
	}
	if !localDrivePath("/home/x", "linux") {
		t.Error("linux path refused")
	}
	if _, err := ServersJSONPath("relative/game"); err == nil {
		t.Error("a relative path was accepted")
	}
}
