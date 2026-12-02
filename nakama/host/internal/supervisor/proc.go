package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

// proc is a long-running child: its output goes through a pipe that only the child holds
// open (so a child that leaves a grandchild behind, pg_ctl on Windows, does not hold up Wait),
// to the component's sink.
type proc struct {
	id      string
	comp    Component
	cmd     *exec.Cmd
	pidFile string

	done     chan struct{} // closed when the process exited
	copyDone chan struct{} // closed when its output is read to the end
	err      error

	mu       sync.Mutex
	expected bool // the supervisor stopped it
}

func (p *proc) pid() int { return p.cmd.Process.Pid }

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) expect() {
	p.mu.Lock()
	p.expected = true
	p.mu.Unlock()
}

func (p *proc) wasExpected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.expected
}

// spawn starts cmd with its stdout and stderr on a pipe read into the component's sink and
// ties it to the supervisor's life (Pdeathsig, or the Windows Job Object). A long-running
// child (track) gets its pid file run/<name>.pid, removed when it exits.
func (s *Supervisor) spawn(id string, c Component, cmd *exec.Cmd, track bool) (*proc, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = w, w
	setProcAttrs(cmd, c)
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return nil, fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	w.Close()
	if err := attachToJob(cmd.Process); err != nil {
		s.logf(id, "%s: could not tie it to ikemen-host's life: %v", c, err)
	}
	p := &proc{id: id, comp: c, cmd: cmd, done: make(chan struct{}), copyDone: make(chan struct{})}
	if track {
		p.pidFile = s.writePidFile(id, c, cmd.Process.Pid, cmd.Path)
	}
	k := s.sinkFor(id, c)
	go func() {
		io.Copy(k, r)
		r.Close()
		k.lw.Flush()
		close(p.copyDone)
	}()
	go func() {
		p.err = cmd.Wait()
		if p.pidFile != "" {
			os.Remove(p.pidFile)
		}
		close(p.done)
	}()
	return p, nil
}

// writePidFile records a long-running child in run/<name>.pid (pid, then executable), so a
// later supervisor can end it if this one is killed (cleanStale). It returns the file's path.
func (s *Supervisor) writePidFile(id string, c Component, pid int, exe string) string {
	path := s.st.Path("run", logName(id, c)+".pid")
	if err := privfile.Write(path, []byte(strconv.Itoa(pid)+"\n"+exe+"\n")); err != nil {
		s.logf(id, "%s: cannot write %s: %v", c, path, err)
		return ""
	}
	return path
}

// checkFree refuses ports that another program already listens on, so a check of "our"
// server never reaches someone else's (a /healthcheck answered by another Nakama).
func checkFree(ports ...int) error {
	for _, port := range ports {
		for _, h := range []string{"127.0.0.1", ""} {
			l, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
			if err != nil {
				return fmt.Errorf("port %d is in use by another program", port)
			}
			l.Close()
		}
	}
	return nil
}

// waitDone waits for p to exit, up to d. It reports whether it did.
func (p *proc) waitDone(d time.Duration) bool {
	select {
	case <-p.done:
		return true
	case <-time.After(d):
		return false
	}
}

// stop interrupts p (SIGINT on Linux and macOS; TerminateProcess on Windows, where a
// CREATE_NO_WINDOW child cannot get a console signal), waits up to grace, then kills it.
func (p *proc) stop(grace time.Duration) {
	p.expect()
	if p.exited() {
		return
	}
	if err := interrupt(p.cmd.Process); err != nil {
		p.cmd.Process.Kill()
	}
	if !p.waitDone(grace) {
		p.cmd.Process.Kill()
		p.waitDone(10 * time.Second)
	}
}

// runOnce runs a short command to completion with its output in the component's log.
func (s *Supervisor) runOnce(ctx context.Context, id string, c Component, cmd *exec.Cmd) error {
	p, err := s.spawn(id, c, cmd, false)
	if err != nil {
		return err
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		p.stop(5 * time.Second)
		<-p.done
		return ctx.Err()
	}
	select {
	case <-p.copyDone:
	case <-time.After(2 * time.Second):
	}
	if p.err != nil {
		return fmt.Errorf("%s %s: %w", filepath.Base(cmd.Path), firstArg(cmd.Args), p.err)
	}
	return nil
}

func firstArg(args []string) string {
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		return args[1]
	}
	return ""
}

// cleanStale ends children a previous supervisor left running (it was killed, and the OS did
// not end them: macOS has no Pdeathsig), found through run/*.pid. A process is only ended when
// its executable is the one the pid file names and lies under <root>/programs or is a program
// configured in host.json, so a reused pid of another program is never touched.
func (s *Supervisor) cleanStale() {
	files, _ := filepath.Glob(s.st.Path("run", "*.pid"))
	allowed := s.programPaths()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		pidText, exe, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
		pid, err := strconv.Atoi(strings.TrimSpace(pidText))
		exe = strings.TrimSpace(exe)
		if err != nil || pid <= 0 || exe == "" {
			os.Remove(f)
			continue
		}
		running, err := exePath(pid)
		switch {
		case err != nil || !samePath(running, exe):
		case underAny(running, allowed):
			s.logf("", "ending %s (pid %d), left running by an earlier ikemen-host", filepath.Base(exe), pid)
			endStale(pid, strings.HasSuffix(filepath.Base(f), "-"+string(Postgres)+".pid"))
		default:
			// A program used from its own place ("existing"): the same executable may run for
			// something else (a system Caddy or PostgreSQL that reused the pid), so it is
			// never ended, only reported.
			s.logf("", "%s (pid %d) may be left running by an earlier ikemen-host; it is not one of ikemen-host's own programs, so it was not ended (end it yourself if its port is busy)", exe, pid)
		}
		os.Remove(f)
	}
}

// programPaths are the folders whose processes cleanStale may end: only <root>/programs (spec
// §2.4.2), where nothing but ikemen-host's own downloads lives. Programs configured from
// their own place (Source "existing", such as /usr/bin/caddy) are left out on purpose.
func (s *Supervisor) programPaths() []string {
	return []string{s.st.Path("programs")}
}

func samePath(a, b string) bool {
	ea, err1 := filepath.EvalSymlinks(a)
	eb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return pathEqual(ea, eb)
}

func underAny(p string, roots []string) bool {
	if e, err := filepath.EvalSymlinks(p); err == nil {
		p = e
	}
	for _, r := range roots {
		if e, err := filepath.EvalSymlinks(r); err == nil {
			r = e
		}
		if pathEqual(p, r) {
			return true
		}
		rel, err := filepath.Rel(r, p)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

// removePidFiles removes pid files of processes that are gone.
func (s *Supervisor) removePidFiles() {
	files, _ := filepath.Glob(s.st.Path("run", "*.pid"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		pidText, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
		pid, _ := strconv.Atoi(strings.TrimSpace(pidText))
		if pid <= 0 || !alive(pid) {
			os.Remove(f)
		}
	}
}
