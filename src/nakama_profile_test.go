package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNakamaServerProfilesFindDefault(t *testing.T) {
	profiles := NakamaServerProfiles{Default: "alpha", Servers: []NakamaServerProfile{{ID: "alpha", Host: "example.org"}}}
	server, ok := profiles.Find("")
	if !ok || server.ID != "alpha" {
		t.Fatalf("Find default = %+v, %v", server, ok)
	}
}

func TestLoadNakamaServerProfiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "servers.json")
	data := []byte(`{"version":1,"default":"alpha","servers":[{"id":"alpha","name":"A","host":"localhost","port":7350,"server_key":"k","ssl":true}]}`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	old := sys.baseDir
	sys.baseDir = ""
	defer func() { sys.baseDir = old }()
	profiles, err := LoadNakamaServerProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	server, ok := profiles.Find("alpha")
	if !ok || server.Port != 7350 || !server.SSL {
		t.Fatalf("unexpected server %+v ok=%v", server, ok)
	}
}

// region_label is read and reaches the client; one server may have a
// shipped row per region (the same host, port and key).
func TestNakamaServerProfileRegionRows(t *testing.T) {
	data := []byte(`{"version":1,"default":"west","servers":[
		{"id":"west","name":"Official","host":"play.example.org","port":7350,"server_key":"k","region":"us-west"},
		{"id":"eu","name":"Official","host":"play.example.org","port":7350,"server_key":"k","region":"eu","region_label":"Europe Central"}]}`)
	profiles, err := parseNakamaServerProfiles("servers.json", data)
	if err != nil {
		t.Fatalf("two region rows of one server: %v", err)
	}
	eu, ok := profiles.Find("eu")
	if !ok || eu.RegionLabel != "Europe Central" {
		t.Fatalf("eu row: %+v %v", eu, ok)
	}
	if cfg := eu.clientConfig(); cfg.Region != "eu" || cfg.RegionLabel != "Europe Central" {
		t.Fatalf("client config: %q %q", cfg.Region, cfg.RegionLabel)
	}
	west, _ := profiles.Find("west")
	if west.RegionLabel != "" || west.clientConfig().RegionLabel != "" {
		t.Fatalf("a row without a label got one: %+v", west)
	}
	// Old builds' field set: the label is omitted when empty.
	raw, err := json.Marshal(west)
	if err != nil || strings.Contains(string(raw), "region_label") {
		t.Fatalf("empty label written: %s (%v)", raw, err)
	}
}
