package supervisor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Log rotation: logs/<name>.log is rotated at RotateSize, keeping RotateKeep old files
// (<name>.log.1 is the newest).
const (
	RotateSize = 10 << 20
	RotateKeep = 3
)

// rotatingFile appends lines to a log file and rotates it by size. Only the supervisor writes
// logs (spec §2.4.2): no child gets a log file of its own.
type rotatingFile struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

func (r *rotatingFile) open() error {
	if r.f != nil {
		return nil
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, fi.Size()
	return nil
}

func (r *rotatingFile) writeLine(line string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	if r.size+int64(len(line))+1 > RotateSize && r.size > 0 {
		r.rotate()
		if err := r.open(); err != nil {
			return err
		}
	}
	n, err := r.f.WriteString(line + "\n")
	r.size += int64(n)
	return err
}

// rotate closes the file and shifts <path> to <path>.1, .1 to .2, ... dropping the oldest.
func (r *rotatingFile) rotate() {
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
	os.Remove(fmt.Sprintf("%s.%d", r.path, RotateKeep))
	for i := RotateKeep - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", r.path, i), fmt.Sprintf("%s.%d", r.path, i+1))
	}
	os.Rename(r.path, r.path+".1")
}

func (r *rotatingFile) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		r.f.Close()
		r.f = nil
	}
}

// logName is the file name (without .log) of a component's log: "<id>-<component>" for a
// server's PostgreSQL and Nakama, "<component>" for the machine's Caddy, relay, DuckDNS
// updates and the supervisor itself.
func logName(id string, c Component) string {
	if id == "" || machineWide(c) {
		return string(c)
	}
	return id + "-" + string(c)
}

// machineWide reports whether a component serves every server on the machine.
func machineWide(c Component) bool {
	switch c {
	case Caddy, Relay, DDNS, SupervisorLog:
		return true
	}
	return false
}

// sink is where one component's lines go: the log file, the terminal for the supervisor's own
// lines, and the event subscribers.
type sink struct {
	id   string
	comp Component
	file *rotatingFile
	sv   *Supervisor
	lw   *lineWriter
}

func (s *Supervisor) sinkFor(id string, c Component) *sink {
	name := logName(id, c)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if k, ok := s.sinks[name]; ok {
		return k
	}
	k := &sink{id: id, comp: c, sv: s, file: &rotatingFile{path: s.st.Path("logs", name+".log")}}
	if machineWide(c) {
		k.id = ""
	}
	k.lw = &lineWriter{r: &s.red, emit: k.line}
	s.sinks[name] = k
	return k
}

// Write takes raw output (a child's pipe); lines are redacted before they go anywhere.
func (k *sink) Write(p []byte) (int, error) { return k.lw.Write(p) }

func (k *sink) line(text string) {
	stamped := time.Now().Format("2006-01-02 15:04:05 ") + text
	if err := k.file.writeLine(stamped); err != nil && k.comp != SupervisorLog {
		k.sv.logf("", "cannot write %s: %v", k.file.path, err)
	}
	if k.comp == SupervisorLog && k.sv.logw != nil {
		io.WriteString(k.sv.logw, stamped+"\n")
	}
	k.sv.emit(Event{Type: EventLog, Server: k.id, Component: k.comp, Line: text})
}

// LogTail returns the last n lines (at most 5000) of a component's log, oldest first. For the
// machine-wide components (caddy, relay, ddns, supervisor) id is ignored.
func (s *Supervisor) LogTail(id string, c Component, n int) []string {
	// Unknown components and invalid ids never become a path (the API passes them through).
	if n <= 0 || !knownComponent(c) || (!machineWide(c) && !hostproto.ValidServerID(id)) {
		return nil
	}
	if n > 5000 {
		n = 5000
	}
	path := s.st.Path("logs", logName(id, c)+".log")
	lines, err := tailLines(path, n)
	if err != nil {
		return nil
	}
	if len(lines) < n {
		older, _ := tailLines(path+".1", n-len(lines))
		lines = append(older, lines...)
	}
	return lines
}

// knownComponent reports whether c is one of the components that have a log.
func knownComponent(c Component) bool {
	switch c {
	case Postgres, Nakama, Caddy, Relay, DDNS, SupervisorLog:
		return true
	}
	return false
}

// tailLines reads the last n lines of a file, reading backwards in blocks.
func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const block = 64 << 10
	end := fi.Size()
	var data []byte
	for end > 0 && bytes.Count(data, []byte{'\n'}) <= n {
		start := end - block
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, end-start)
		if _, err := f.ReadAt(chunk, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		data = append(chunk, data...)
		end = start
	}
	text := strings.TrimRight(string(data), "\n")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	if end > 0 && len(lines) > 0 {
		lines = lines[1:] // the first one may be cut
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// logPath is a log file's path (tests and the API's download).
func (s *Supervisor) logPath(id string, c Component) string {
	return filepath.Join(s.st.Path("logs"), logName(id, c)+".log")
}
