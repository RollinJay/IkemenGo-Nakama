package autostart

import (
	"bytes"
	"context"
	"encoding/xml"
	"path/filepath"
	"strings"
	"time"
)

// launchAgentPlist is the LaunchAgent of spec §4.4. Its output goes to /dev/null: the
// supervisor writes its own redacted logs, so nothing token-bearing reaches launchd.
func launchAgentPlist(label, exe string, args []string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n" +
		`<plist version="1.0">` + "\n" +
		"<dict>\n" +
		"\t<key>Label</key>\n\t<string>" + xmlText(label) + "</string>\n" +
		"\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{exe}, args...) {
		b.WriteString("\t\t<string>" + xmlText(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n" +
		"\t<key>RunAtLoad</key>\n\t<true/>\n" +
		"\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n" +
		"\t<key>StandardOutPath</key>\n\t<string>/dev/null</string>\n" +
		"\t<key>StandardErrorPath</key>\n\t<string>/dev/null</string>\n" +
		"</dict>\n" +
		"</plist>\n")
	return b.String()
}

// xmlText escapes s for XML character data.
func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (e env) plistPath() string {
	if e.dir != "" {
		return filepath.Join(e.dir, e.names.label+".plist")
	}
	return filepath.Join(e.home, "Library", "LaunchAgents", e.names.label+".plist")
}

func (e env) launchdTarget() string { return "gui/" + e.uid + "/" + e.names.label }

// inOwnJob reports whether this process is the LaunchAgent itself (launchd sets
// XPC_SERVICE_NAME to the job's label). Then `launchctl bootout` of the label would stop this
// very process, and with it the servers and the request that asked for the change.
func (e env) inOwnJob() bool { return e.xpcService != "" && e.xpcService == e.names.label }

func (e env) enableMac(ctx context.Context, exe string, args []string) error {
	path := e.plistPath()
	if err := writeFile(path, []byte(launchAgentPlist(e.names.label, exe, args))); err != nil {
		return err
	}
	if e.dir != "" {
		return nil
	}
	if e.inOwnJob() {
		// This process is the loaded job: it keeps running, and launchd reads the new plist at
		// the next login.
		return nil
	}
	var err error
	// An older version of the job may be loaded; bootstrap refuses a loaded label.
	_, _ = e.run(ctx, "launchctl", "bootout", e.launchdTarget())
	// launchd may still be tearing that job down, and bootstrap then fails ("5: Input/output
	// error"); it succeeds a moment later.
	var out []byte
	for try := 0; ; try++ {
		if out, err = e.run(ctx, "launchctl", "bootstrap", "gui/"+e.uid, path); err == nil {
			return nil
		}
		if try == 2 {
			return cmdError("launchctl bootstrap", out, err)
		}
		select {
		case <-ctx.Done():
			return cmdError("launchctl bootstrap", out, err)
		case <-time.After(e.retryWait):
		}
	}
}

func (e env) disableMac(ctx context.Context) error {
	path := e.plistPath()
	// Run as the job itself, only the plist goes: the running server keeps going until it is
	// quit, and launchd does not start it at the next login.
	if e.dir == "" && exists(path) && !e.inOwnJob() {
		// Not loaded is fine; the plist is removed either way.
		_, _ = e.run(ctx, "launchctl", "bootout", e.launchdTarget())
	}
	return removeFile(path)
}

func (e env) statusMac(context.Context) (bool, string, error) {
	if exists(e.plistPath()) {
		return true, Launchd, nil
	}
	return false, "", nil
}
