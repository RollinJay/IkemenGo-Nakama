package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// processCommandLine: an option whose value may be left out (-ip, the
// -server-*-ranking checks, -speedtest, -framerate) is blank without one and
// never takes a following -flag as its value.
func TestProcessCommandLineOptionalValues(t *testing.T) {
	cases := []struct {
		args []string
		want map[string]string
	}{
		{[]string{"-ip"}, map[string]string{"-ip": ""}},
		{[]string{"-ip", "1.2.3.4"}, map[string]string{"-ip": "1.2.3.4"}},
		{[]string{"-ip", "1.2.3.4", "-nosound"}, map[string]string{"-ip": "1.2.3.4", "-nosound": "true"}},
		{[]string{"-ip", "-nosound"}, map[string]string{"-ip": "", "-nosound": "true"}},
		{[]string{"-nosound", "-ip"}, map[string]string{"-ip": "", "-nosound": "true"}},
		{[]string{"-ip", "-windowed", "kfm"}, map[string]string{"-ip": "", "-windowed": "true"}},
		{[]string{"-ip", "-log", "x.log"}, map[string]string{"-ip": "", "-log": "x.log"}},
		{[]string{"kfm", "kfm", "-ip", "-nosound"}, map[string]string{"-p1": "kfm", "-p2": "kfm", "-ip": "", "-nosound": "true"}},
		{[]string{"-server-describe-ranking", "-debug"}, map[string]string{"-server-describe-ranking": "", "-debug": "true"}},
		{[]string{"-server-describe-ranking", "mods"}, map[string]string{"-server-describe-ranking": "mods"}},
		{[]string{"-server-check-ranking", "-nosound", "a.yml"}, map[string]string{"-server-check-ranking": "", "-nosound": "true"}},
		{[]string{"-speedtest", "-nosound"}, map[string]string{"-speedtest": "", "-nosound": "true"}},
		{[]string{"-framerate", "-windowed", "kfm"}, map[string]string{"-framerate": "", "-windowed": "true"}},
		{[]string{"-framerate", "120"}, map[string]string{"-framerate": "120"}},
		// Unchanged: a value-expecting option left last is "true", and a
		// negative number is a value.
		{[]string{"-loadmotif"}, map[string]string{"-loadmotif": "true"}},
		{[]string{"-p1", "kfm", "-p2", "-1"}, map[string]string{"-p1": "kfm", "-p2": "-1"}},
	}
	saved, savedFlags := os.Args, sys.cmdFlags
	defer func() { os.Args, sys.cmdFlags = saved, savedFlags }()
	for _, c := range cases {
		os.Args = append([]string{"Ikemen_GO"}, c.args...)
		processCommandLine()
		if !reflect.DeepEqual(sys.cmdFlags, c.want) {
			t.Errorf("%s: got %q, want %q", strings.Join(c.args, " "), sys.cmdFlags, c.want)
		}
	}
}
