package programs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestRealDownloads installs the real manifest assets for this platform (about 60 MB from
// GitHub and Maven Central) and checks the versions they report. It runs only with
// IKEMEN_HOST_NET_TEST=1. Set IKEMEN_HOST_PROGRAMS_CACHE to keep the archives between runs.
// It also reports what spec §3.8 lists as unverified: the archive layouts, and on Windows
// whether PostgreSQL imports the VC++ runtime.
func TestRealDownloads(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_NET_TEST") != "1" {
		t.Skip("set IKEMEN_HOST_NET_TEST=1 to download the real programs")
	}
	st := openStore(t)
	in := &Installer{St: st, Progress: func(p Program, done, total int64) {}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	m := Embedded()
	for _, p := range All {
		ref, err := in.Install(ctx, p, "")
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		got, err := ProbeVersion(p, ref.Path)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if major(got) != major(m.Default(p)) {
			t.Errorf("%s reports %s, manifest says %s", p, got, m.Default(p))
		}
		t.Logf("%s %s installed at %s (reports %s)", p, ref.Version, ref.Path, got)
		if p == PostgreSQL {
			ents, _ := os.ReadDir(filepath.Join(ref.Path, "bin"))
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Logf("postgresql bin/: %v", names)
			if runtime.GOOS == "windows" {
				vc, err := VCRuntimeImports(ref.Path)
				t.Logf("VC++ runtime imports: %v %v", vc, err)
			}
		}
	}
}
