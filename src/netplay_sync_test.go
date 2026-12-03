package main

import (
	"strings"
	"testing"

	"gopkg.in/ini.v1"
)

// syncTestConfig is a configuration with common files and code (Common.*,
// its keys in lower case as the configuration file loads them) and a host
// setting.
func syncTestConfig(lua string, life float32) Config {
	var cfg Config
	cfg.IniFile = ini.Empty()
	cfg.Common.Lua = map[string][]string{"lua": {lua}}
	cfg.Common.States = map[string][]string{"states": {"common1.cns"}}
	cfg.Options.Life = life
	return cfg
}

func syncTestSettings(t *testing.T, cfg Config) []SyncSetting {
	t.Helper()
	settings, err := collectSyncSettings(&cfg, syncHost)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func syncSettingValue(settings []SyncSetting, path string) (string, bool) {
	for _, st := range settings {
		if st.Path == path {
			return st.Value, true
		}
	}
	return "", false
}

// A netplay host or a replay file sets this game's host settings for the
// session, but never its common files and code (Common.*, Lua run every frame
// included): they must be this game's, or the session does not start. A
// setting this game does not have is ignored.
func TestSessionHostSettings(t *testing.T) {
	warning := sys.sessionWarning
	t.Cleanup(func() { sys.sessionWarning = warning })
	local := syncTestSettings(t, syncTestConfig("print('ok')", 100))
	if _, ok := syncSettingValue(local, "Common.lua"); !ok {
		t.Fatalf("no Common.lua setting in %v", local)
	}

	out, err := sessionHostSettings(local, syncTestSettings(t, syncTestConfig("print('ok')", 50)))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := syncSettingValue(out, "Options.Life"); v != "50" {
		t.Fatalf("Options.Life %q, want the host's 50 (%v)", v, out)
	}
	for _, st := range out {
		if strings.HasPrefix(st.Path, "Common.") {
			t.Fatalf("a common setting is applied: %v", st)
		}
	}

	changed := syncTestSettings(t, syncTestConfig("os.exit()", 100))
	missing := syncTestSettings(t, syncTestConfig("print('ok')", 100))
	added := append(append([]SyncSetting(nil), missing...), SyncSetting{Path: "Common.air", Value: "x.air"})
	for i, st := range missing {
		if st.Path == "Common.states" {
			missing = append(missing[:i:i], missing[i+1:]...)
			break
		}
	}
	for name, incoming := range map[string][]SyncSetting{"changed": changed, "missing": missing, "added": added} {
		sys.sessionWarning = ""
		if _, err := sessionHostSettings(local, incoming); err == nil || !strings.Contains(sys.sessionWarning, "Common.") {
			t.Errorf("%s common setting: err %v, warning %q", name, err, sys.sessionWarning)
		}
	}

	unknown := append(syncTestSettings(t, syncTestConfig("print('ok')", 100)), SyncSetting{Path: "Options.Unknown", Value: "1"})
	if out, err := sessionHostSettings(local, unknown); err != nil {
		t.Fatal(err)
	} else if _, ok := syncSettingValue(out, "Options.Unknown"); ok {
		t.Fatal("a setting this game does not have is applied")
	}
}

// A replay whose common Lua code differs does not start, and changes nothing;
// one whose host settings differ applies them for the session, and records
// the common settings with them.
func TestSessionOverrideRefusesCommonCode(t *testing.T) {
	warning := sys.sessionWarning
	t.Cleanup(func() { sys.sessionWarning = warning })
	s := &System{}
	s.cfg = syncTestConfig("print('ok')", 100)
	if err := s.beginSessionOverride("replay", nil, syncTestSettings(t, syncTestConfig("os.exit()", 100)), ""); err == nil {
		t.Fatal("a replay's common Lua code was accepted")
	}
	if s.netplayOverride.Active || s.cfg.Common.Lua["lua"][0] != "print('ok')" {
		t.Fatalf("the refused replay changed the game: %v %v", s.netplayOverride.Active, s.cfg.Common.Lua)
	}

	if err := s.beginSessionOverride("replay", nil, syncTestSettings(t, syncTestConfig("print('ok')", 50)), ""); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Options.Life != 50 {
		t.Fatalf("Life %v, want the replay's 50", s.cfg.Options.Life)
	}
	if _, ok := syncSettingValue(s.currentReplayHeader().Host, "Common.lua"); !ok {
		t.Fatal("the session's header does not record the common settings")
	}
	if err := s.endSyncSessionOverride(); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Options.Life != 100 {
		t.Fatalf("Life %v after the session, want 100", s.cfg.Options.Life)
	}
}

// A replay or netplay host cannot set a palette count a character's palette
// table cannot be allocated with, and a session whose settings fail to apply
// leaves this game's settings as they were.
func TestSessionOverrideBounds(t *testing.T) {
	warning := sys.sessionWarning
	t.Cleanup(func() { sys.sessionWarning = warning })
	s := &System{}
	s.cfg = syncTestConfig("print('ok')", 100)
	s.cfg.Config.PaletteMax = 100
	with := func(path, value string) []SyncSetting {
		cfg := syncTestConfig("print('ok')", 50)
		cfg.Config.PaletteMax = 100
		settings := syncTestSettings(t, cfg)
		for i := range settings {
			if settings[i].Path == path {
				settings[i].Value = value
			}
		}
		return settings
	}
	for value, want := range map[string]int{"-1": 1, "2000000000": 10000} {
		if err := s.beginSessionOverride("replay", nil, with("Config.PaletteMax", value), ""); err != nil {
			t.Fatal(err)
		}
		if s.cfg.Config.PaletteMax != want {
			t.Errorf("PaletteMax %s applied as %d, want %d", value, s.cfg.Config.PaletteMax, want)
		}
		if err := s.endSyncSessionOverride(); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.beginSessionOverride("netplay", nil, with("Options.Time", "not a number"), ""); err == nil {
		t.Fatal("a setting that cannot apply was accepted")
	}
	if s.netplayOverride.Active || s.cfg.Options.Life != 100 {
		t.Fatalf("the failed session changed the game: active %v, Life %v", s.netplayOverride.Active, s.cfg.Options.Life)
	}
}

// A netplay host or a replay file cannot switch on this game's debug
// switches (disk logs, the desync test): they keep this game's values, both
// ways, while the host's other settings apply. They stay host settings, so
// the settings list both games compare is unchanged.
func TestSessionHostSettingsKeepLocalDebugSwitches(t *testing.T) {
	warning := sys.sessionWarning
	t.Cleanup(func() { sys.sessionWarning = warning })
	debug := func(cfg *Config, on bool, frames int) {
		r := &cfg.Netplay.Rollback
		r.StateLogsEnabled, r.GgpoLogsEnabled, r.DesyncTest, r.DesyncTestAI = on, on, on, on
		r.DesyncTestFrames = frames
	}
	guest := syncTestConfig("print('ok')", 100)
	debug(&guest, false, 0)
	host := syncTestConfig("print('ok')", 50)
	debug(&host, true, 8)
	local, incoming := syncTestSettings(t, guest), syncTestSettings(t, host)
	for path := range localOnlySyncPaths {
		found := false
		for _, st := range incoming {
			found = found || strings.EqualFold(st.Path, path)
		}
		if !found {
			t.Fatalf("%s is not a host setting (sent in %v)", path, incoming)
		}
	}
	if err := validateHostSignature(local, incoming); err != nil {
		t.Fatalf("the settings lists differ: %v", err)
	}
	out, err := sessionHostSettings(local, incoming)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range out {
		if isLocalOnlySyncPath(st.Path) {
			t.Errorf("the host's %s=%s is applied", st.Path, st.Value)
		}
	}

	s := &System{}
	for _, c := range []struct {
		name         string
		own, session Config
		on           bool
	}{{"guest off, host on", guest, host, false}, {"guest on, host off", host, guest, true}} {
		s.cfg = c.own
		if err := s.beginSessionOverride("netplay", nil, syncTestSettings(t, c.session), ""); err != nil {
			t.Fatal(err)
		}
		r := s.cfg.Netplay.Rollback
		if r.StateLogsEnabled != c.on || r.GgpoLogsEnabled != c.on || r.DesyncTest != c.on || r.DesyncTestAI != c.on ||
			(r.DesyncTestFrames > 0) != c.on {
			t.Errorf("%s: the session's debug switches are %+v", c.name, r)
		}
		if s.cfg.Options.Life != c.session.Options.Life {
			t.Errorf("%s: Life %v, want the host's %v", c.name, s.cfg.Options.Life, c.session.Options.Life)
		}
		if err := s.endSyncSessionOverride(); err != nil {
			t.Fatal(err)
		}
	}
}
