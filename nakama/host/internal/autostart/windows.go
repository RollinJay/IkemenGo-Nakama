package autostart

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// runKey is the HKCU key of the fallback.
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// regOps reads and writes values of the HKCU Run key.
type regOps interface {
	setRun(name, value string) error
	deleteRun(name string) error // a missing value is fine
	getRun(name string) (value string, ok bool, err error)
}

// taskXML is the Task Scheduler definition of spec §4.4: at the logon of userID, as that user
// with a limited token, no battery or time limits, restarted on failure.
func taskXML(task, userID, exe string, args []string) string {
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Starts IKEMEN Server Host when you log on.</Description>
    <URI>\` + xmlText(task) + `</URI>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + xmlText(userID) + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + xmlText(userID) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + xmlText(exe) + `</Command>
      <Arguments>` + xmlText(windowsCommandLine(args)) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
}

// runValueData is the Run value: the quoted program and its arguments.
func runValueData(exe string, args []string) string {
	s := `"` + exe + `"`
	if len(args) > 0 {
		s += " " + windowsCommandLine(args)
	}
	return s
}

// regFileText is the .reg form of the Run value (what IKEMEN_HOST_AUTOSTART_DIR receives).
func regFileText(name, data string) string {
	esc := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) }
	return "Windows Registry Editor Version 5.00\n\n[HKEY_CURRENT_USER\\" + runKey + "]\n\"" + esc(name) + "\"=\"" + esc(data) + "\"\n"
}

// windowsCommandLine joins args the way Windows programs (CommandLineToArgvW and Go's own
// os.Args) split them again.
func windowsCommandLine(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = escapeArg(a)
	}
	return strings.Join(q, " ")
}

// escapeArg is syscall.EscapeArg, which exists only in Windows builds.
func escapeArg(s string) string {
	if s == "" {
		return `""`
	}
	needsBackslash, hasSpace := false, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\\':
			needsBackslash = true
		case ' ', '\t':
			hasSpace = true
		}
	}
	if !needsBackslash && !hasSpace {
		return s
	}
	if !needsBackslash {
		return `"` + s + `"`
	}
	var b []byte
	if hasSpace {
		b = append(b, '"')
	}
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		default:
			slashes = 0
		case '\\':
			slashes++
		case '"':
			for ; slashes > 0; slashes-- {
				b = append(b, '\\')
			}
			b = append(b, '\\')
		}
		b = append(b, c)
	}
	if hasSpace {
		for ; slashes > 0; slashes-- {
			b = append(b, '\\')
		}
		b = append(b, '"')
	}
	return string(b)
}

// utf16File is text as Windows tools want it: UTF-16LE with a byte order mark and CRLF lines.
func utf16File(text string) []byte {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	u := utf16.Encode([]rune(strings.ReplaceAll(text, "\n", "\r\n")))
	b := make([]byte, 2+2*len(u))
	b[0], b[1] = 0xff, 0xfe
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2+2*i:], c)
	}
	return b
}

func (e env) taskFile() string { return filepath.Join(e.dir, e.names.task+".xml") }
func (e env) regFile() string  { return filepath.Join(e.dir, e.names.runValue+".reg") }

func (e env) enableWindows(ctx context.Context, exe string, args []string) error {
	if e.winUser == "" {
		return errors.New("autostart: unknown Windows user")
	}
	xmlData := utf16File(taskXML(e.names.task, e.winUser, exe, args))
	runData := runValueData(exe, args)
	useTask := e.mechanism != HKCURun
	if e.dir != "" {
		if useTask {
			return errors.Join(writeFile(e.taskFile(), xmlData), removeFile(e.regFile()))
		}
		return errors.Join(writeFile(e.regFile(), utf16File(regFileText(e.names.runValue, runData))), removeFile(e.taskFile()))
	}
	var taskErr error
	if useTask {
		if taskErr = e.createTask(ctx, xmlData); taskErr == nil {
			// One mechanism at a time.
			return e.reg.deleteRun(e.names.runValue)
		}
	}
	// Fallback (spec §4.4): schtasks refused, typically "Access is denied" on managed PCs. The
	// message is localized, so any refusal falls back.
	if err := e.reg.setRun(e.names.runValue, runData); err != nil {
		return errors.Join(taskErr, err)
	}
	return nil
}

// createTask registers the task from its XML through a temporary file.
func (e env) createTask(ctx context.Context, xmlData []byte) error {
	f, err := os.CreateTemp(e.tempDir, "ikemen-host-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(xmlData); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if out, err := e.run(ctx, "schtasks", "/Create", "/TN", e.names.task, "/XML", f.Name(), "/F"); err != nil {
		return cmdError("schtasks /Create", out, err)
	}
	return nil
}

// taskExists asks schtasks for the task. The answer must name it: Wine's schtasks, for one,
// answers a query for any name with success and no output.
func (e env) taskExists(ctx context.Context) bool {
	out, err := e.run(ctx, "schtasks", "/Query", "/TN", e.names.task)
	return err == nil && strings.Contains(string(out), e.names.task)
}

func (e env) disableWindows(ctx context.Context) error {
	if e.dir != "" {
		return errors.Join(removeFile(e.taskFile()), removeFile(e.regFile()))
	}
	var errs []error
	if e.taskExists(ctx) {
		if out, err := e.run(ctx, "schtasks", "/Delete", "/TN", e.names.task, "/F"); err != nil {
			errs = append(errs, cmdError("schtasks /Delete", out, err))
		}
	}
	if err := e.reg.deleteRun(e.names.runValue); err != nil {
		errs = append(errs, fmt.Errorf("autostart: removing the Run value: %w", err))
	}
	return errors.Join(errs...)
}

func (e env) statusWindows(ctx context.Context) (bool, string, error) {
	if e.dir != "" {
		switch {
		case exists(e.taskFile()):
			return true, TaskScheduler, nil
		case exists(e.regFile()):
			return true, HKCURun, nil
		}
		return false, "", nil
	}
	if e.taskExists(ctx) {
		return true, TaskScheduler, nil
	}
	_, ok, err := e.reg.getRun(e.names.runValue)
	if err != nil {
		return false, "", err
	}
	if ok {
		return true, HKCURun, nil
	}
	return false, "", nil
}
