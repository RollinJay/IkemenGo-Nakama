package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
)

func TestCheck(t *testing.T) {
	win := result{Firewall: firewall.Report{Firewall: "windows-defender", Enabled: "yes",
		NetworkProfiles: []firewall.NetworkProfile{{Name: "Ethernet", Category: "Private"}}}, SmartAppControl: firewall.SACNotPresent}
	if p := check("windows", win); len(p) != 0 {
		t.Fatalf("a full Windows answer: %v", p)
	}
	bad := win
	bad.Firewall.NetworkProfiles = nil
	bad.SmartAppControl = firewall.SACUnknown
	if p := check("windows", bad); len(p) != 2 {
		t.Fatalf("missing profiles and SAC: %v", p)
	}
	mac := result{Firewall: firewall.Report{Firewall: "macos", Enabled: "no"}, SmartAppControl: firewall.SACNotPresent}
	if p := check("darwin", mac); len(p) != 0 {
		t.Fatalf("macOS: %v", p)
	}
	mac.Firewall.Enabled = "unknown"
	if p := check("darwin", mac); len(p) != 1 {
		t.Fatalf("macOS unknown: %v", p)
	}
	if p := check("linux", result{Firewall: firewall.Report{Firewall: "unknown"}}); len(p) != 0 {
		t.Fatalf("Linux needs no answer: %v", p)
	}
	tm := result{Firewall: firewall.Report{Findings: []firewall.Finding{{ID: "test_mode"}}}}
	if p := check("linux", tm); len(p) != 1 || !strings.Contains(p[0], "IKEMEN_HOST_TEST_OS_READERS") {
		t.Fatalf("test mode: %v", p)
	}
}

// In test mode without IKEMEN_HOST_TEST_OS_READERS nothing is read, and -strict says so.
func TestTestModeReadsNothing(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	t.Setenv("IKEMEN_HOST_TEST_OS_READERS", "")
	var stdout, stderr bytes.Buffer
	if err := run(nil, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var r result
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Firewall.Firewall != "unknown" || r.SmartAppControl != firewall.SACUnknown {
		t.Fatalf("read in test mode: %+v", r)
	}
	if err := run([]string{"-strict"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "test mode") {
		t.Fatalf("-strict in test mode: %v", err)
	}
}
