package api

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// HostLogComponent names ikemen-host's own log (the flows' and the API's messages) in
// GET /api/servers/{id}/logs and in the events.
const HostLogComponent = "host"

const (
	flowLogMax = 10 << 20
	flowLogTag = "ikemen-host.log"
)

// FlowLog is logs/ikemen-host.log: the messages of the host flows (publishing, polling,
// mirroring) and of the API, redacted, rotated at 10 MB with one old file kept.
type FlowLog struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	size   int64
	redact func(string) string
	term   io.Writer
}

// NewFlowLog opens logs/ikemen-host.log. redact removes secrets; term (or nil) also gets each
// line.
func NewFlowLog(st *store.Store, redact func(string) string, term io.Writer) *FlowLog {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	return &FlowLog{path: st.Path("logs", flowLogTag), redact: redact, term: term}
}

// Logf writes one line.
func (l *FlowLog) Logf(format string, args ...any) {
	line := l.redact(strings.TrimRight(fmt.Sprintf(format, args...), "\n"))
	line = strings.ReplaceAll(line, "\n", " | ")
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.term != nil {
		fmt.Fprintf(l.term, "%s %s\n", stamp, line)
	}
	if l.f == nil {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		fi, _ := f.Stat()
		l.f = f
		if fi != nil {
			l.size = fi.Size()
		}
	}
	n, _ := fmt.Fprintf(l.f, "%s %s\n", stamp, line)
	l.size += int64(n)
	if l.size > flowLogMax {
		l.f.Close()
		l.f = nil
		os.Rename(l.path, l.path+".1")
	}
}

// Close closes the file.
func (l *FlowLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// tailFile returns the last n lines of a log file (and of its rotated predecessor when
// needed), oldest first.
func tailFile(path string, n int) []string {
	read := func(p string) []string {
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		var lines []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lines = append(lines, sc.Text())
			if len(lines) > 2*n {
				lines = append([]string(nil), lines[len(lines)-n:]...)
			}
		}
		return lines
	}
	lines := read(path)
	if len(lines) < n {
		lines = append(read(path+".1"), lines...)
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func (s *Server) hostLogTail(n int) []string {
	return tailFile(filepath.Join(s.st.Root, "logs", flowLogTag), n)
}
