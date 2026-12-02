package programs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The alternate-port path needs Caddy's DuckDNS module: `caddy list-modules` tells whether a
// Caddy has it.
func TestCaddyHasModule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as fake programs")
	}
	dir := t.TempDir()
	write := func(name, out string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("#!/bin/sh\n[ \"$1\" = list-modules ] || exit 2\nprintf '"+out+"'\n"), 0o755)
		return p
	}
	stock := write("stock", "admin.api.load\\ndns.providers.cloudflare\\ntls.issuance.acme\\n\\n  Standard modules: 3\\n")
	duck := write("duck", "admin.api.load\\ndns.providers.duckdns\\ntls.issuance.acme\\n")
	if ok, err := CaddyHasModule(stock, DuckDNSModule); ok || err != nil {
		t.Errorf("stock Caddy: %v, %v", ok, err)
	}
	if ok, err := CaddyHasModule(duck, DuckDNSModule); !ok || err != nil {
		t.Errorf("DuckDNS build: %v, %v", ok, err)
	}
	if _, err := CaddyHasModule(filepath.Join(dir, "missing"), DuckDNSModule); err == nil {
		t.Error("a missing Caddy gave no error")
	}
	if _, err := CaddyHasModule("", DuckDNSModule); err == nil {
		t.Error("no Caddy gave no error")
	}
}
