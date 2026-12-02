package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

// The launch file holds the token (not its path), is private, and old ones are cleared.
func TestWriteLaunchFile(t *testing.T) {
	root := t.TempDir()
	if err := privfile.MkdirPrivate(filepath.Join(root, "run")); err != nil {
		t.Fatal(err)
	}
	tok := strings.Repeat("ab", 32)
	now := time.Now()
	old, err := writeLaunchFile(root, 17385, tok, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(old, tok) {
		t.Fatal("the token is in the launch file's path")
	}
	if err := privfile.Verify(old); err != nil {
		t.Fatalf("launch file not private: %v", err)
	}
	b, _ := os.ReadFile(old)
	if !strings.Contains(string(b), `value="`+tok+`"`) || !strings.Contains(string(b), `action="http://127.0.0.1:17385/launch"`) {
		t.Fatalf("launch file: %s", b)
	}
	stale := now.Add(-launchFileMaxAge - time.Minute)
	os.Chtimes(old, stale, stale)
	p, err := writeLaunchFile(root, 17385, tok, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("a stale launch file was kept")
	}
	if _, err := os.Stat(p); err != nil {
		t.Error(err)
	}
}
