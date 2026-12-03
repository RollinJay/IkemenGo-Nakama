package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/ui"
)

// windowsConsoleNote is what the console window says while the supervisor runs (spec §4.2).
const windowsConsoleNote = "Keep this window open while your server runs: closing it stops the server. With Start with Windows on, a copy without a window runs it from your next logon."

// cmdRun is the supervisor (spec §1.6 run, §2.4.6): it takes the data folder, binds the UI
// port on 127.0.0.1 before anything else is opened (a failed bind stops here, with no browser),
// writes run/supervisor.json, starts the API, the jobs and the servers, and opens the browser
// with a one-time launch link. SIGINT, SIGTERM and SIGHUP stop everything cleanly. When another
// supervisor already holds the data folder it opens that one instead (or, with --no-browser,
// exits 0, so a LaunchAgent that starts while the user runs ikemen-host is not restarted
// again and again).
func cmdRun(a *app, args []string) int {
	fs := a.flags("run")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser")
	background := fs.Bool("background", false, "start the supervisor in the background and return")
	uiPort := fs.Int("ui-port", 0, "the UI port on 127.0.0.1 (default from host.json, 7380)")
	fs.Bool("default", false, "(internal) set when ikemen-host starts with no command")
	pos, err := parse(fs, args)
	if err != nil || len(pos) > 0 {
		return a.usageErr("run")
	}
	root, err := a.root()
	if err != nil {
		return a.fail(err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		return a.fail(errors.New("ikemen-host does not run as root (PostgreSQL refuses it). Create a user and run it as that user: adduser ikemen; loginctl enable-linger ikemen"))
	}
	if *background {
		return a.startBackground(root, *noBrowser, *uiPort)
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, quit := context.WithCancel(sigCtx)
	defer quit()
	a.ctx = ctx
	st, err := store.Open(root)
	if errors.Is(err, store.ErrLocked) {
		if *noBrowser {
			fmt.Fprintln(a.errw, "ikemen-host is already running for "+root)
			return 0
		}
		if _, err := api.ReadSupervisorFile(root); errors.Is(err, api.ErrNotRunning) {
			// The lock is held by a command (a setup, a backup), not by a supervisor.
			return a.fail(fmt.Errorf("another ikemen-host command is using %s; try again when it has finished", root))
		}
		return a.openRunning(root, false)
	}
	if errors.Is(err, store.ErrUnsafePermissions) {
		return a.fail(fmt.Errorf("%w. Choose another data folder with --data: a new folder that ikemen-host makes itself (it keeps other users on this PC out), not one on a FAT/exFAT drive or a network share", err))
	}
	if err != nil {
		return a.fail(err)
	}
	defer st.Close()
	host, err := st.LoadHost()
	if err != nil {
		return a.fail(err)
	}
	port := host.UIPort
	if *uiPort != 0 {
		port = *uiPort
	}
	if err := store.CheckPort(port); err != nil {
		return a.fail(err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		fmt.Fprintf(a.errw, "Port %d is in use by another program. Close it, or start with --ui-port <another port>.\n", port)
		return 1
	}
	auth, err := api.NewAuth(port)
	if err == nil {
		err = auth.WriteSupervisorFile(st)
	}
	if err != nil {
		ln.Close()
		return a.fail(err)
	}
	defer api.RemoveSupervisorFile(st.Root)

	tty := a.stdoutTTY() && !isBackgroundExe(a.env.Exe)
	var term io.Writer
	if tty {
		term = a.out
	}
	sup := supervisor.New(st, term)
	sup.SetWakeLock(host.WakeLock)
	flog := api.NewFlowLog(st, sup.Redact, term)
	defer flog.Close()
	srv := api.New(api.Config{Store: st, Sup: sup, Live: true, Auth: auth, Version: a.env.Version, UI: ui.Handler(),
		SafeClient: SafeClient, ForkClient: regional.ForkClient, OS: api.RealOS(), Logf: flog.Logf, Background: !tty,
		Quit: quit})
	setFlowLogs(srv.Logf)
	if err := api.FinishPendingSwaps(st); err != nil {
		srv.Logf("program updates: %v", err)
	}
	if err := api.SyncBundles(st); err != nil {
		srv.Logf("modules bundles: %v", err)
	}
	srv.EnsureJobs()
	// Each time a server's Nakama passes its healthcheck, (re)write its signed info.json.
	sup.OnServerStarted(func(id string) error {
		_, err := publicinfo.WriteInfo(st, id)
		return err
	})
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: log.New(io.Discard, "", 0)}
	go hs.Serve(ln)
	srv.Logf("ikemen-host %s: the UI listens on 127.0.0.1:%d", a.env.Version, port)

	// Token-bearing links go only to a terminal, never to systemd, launchd or a log.
	if tty {
		fmt.Fprintf(a.out, "IKEMEN Server Host is running for %s.\n", root)
		fmt.Fprintf(a.out, "Open it (this link works once, for a minute): %s\n", auth.LaunchURL())
		fmt.Fprintln(a.out, "Later, or from another terminal: ikemen-host open")
		if runtime.GOOS == "linux" && !*noBrowser {
			fmt.Fprintln(a.out, "If the browser that opens says it cannot open the file (a snap or flatpak browser), use the link above.")
		}
		if runtime.GOOS == "windows" {
			fmt.Fprintln(a.out, windowsConsoleNote)
		}
		fmt.Fprintln(a.out, "Press Ctrl-C to stop the servers.")
	}
	if !*noBrowser {
		if err := a.openLaunch(st.Root, port, auth.NewLaunchToken()); err != nil && tty {
			fmt.Fprintf(a.out, "Could not open a browser (%v); use the link above or: ikemen-host open --print\n", err)
		}
	}
	sup.Run(ctx)
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if hs.Shutdown(sctx) != nil {
		hs.Close()
	}
	cancel()
	srv.Logf("stopped")
	return 0
}

// launchFileNote is for browsers that cannot read the private launch file: a browser
// installed as a snap or flatpak may not open files under a hidden folder such as
// ~/.local/share. The printed link works there.
const launchFileNote = "If the browser says it cannot open or find the file (a browser installed as a snap or flatpak), run: ikemen-host open --print and open that link."

// openRunning opens (or with print, prints) a launch link of the supervisor that holds root.
func (a *app) openRunning(root string, print bool) int {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	port, token, err := api.Handoff(ctx, root)
	if err != nil {
		return a.fail(err)
	}
	u := api.LaunchURL(port, token)
	if print {
		fmt.Fprintln(a.out, u)
		return 0
	}
	if err := a.openLaunch(root, port, token); err != nil {
		if a.stdoutTTY() {
			fmt.Fprintf(a.out, "Could not open a browser (%v). Open this link (it works once, for a minute): %s\n", err, u)
			return 0
		}
		return a.fail(fmt.Errorf("could not open a browser (%v); run: ikemen-host open --print", err))
	}
	if a.stdoutTTY() {
		fmt.Fprintln(a.out, "Opened IKEMEN Server Host in your browser.")
		if runtime.GOOS == "linux" {
			fmt.Fprintln(a.out, launchFileNote)
		}
	}
	return 0
}

// cmdQuit stops the running supervisor (its servers stop cleanly first).
func cmdQuit(a *app, args []string) int {
	if pos, err := parse(a.flags("quit"), args); err != nil || len(pos) > 0 {
		return a.usageErr("quit")
	}
	root, err := a.root()
	if err != nil {
		return a.fail(err)
	}
	c, err := api.Dial(a.ctx, root)
	if err != nil {
		return a.fail(err)
	}
	if err := c.Do(a.ctx, http.MethodPost, "/api/quit", nil, nil); err != nil {
		return a.fail(err)
	}
	fmt.Fprintln(a.errw, "The supervisor is stopping its servers and will exit.")
	return 0
}

// cmdOpen opens the running supervisor's UI through the hand-off.
func cmdOpen(a *app, args []string) int {
	fs := a.flags("open")
	print := fs.Bool("print", false, "print the one-time link instead of opening a browser")
	if pos, err := parse(fs, args); err != nil || len(pos) > 0 {
		return a.usageErr("open")
	}
	root, err := a.root()
	if err != nil {
		return a.fail(err)
	}
	return a.openRunning(root, *print)
}

// startBackground starts `run --no-browser` detached from this terminal (on Windows the
// ikemen-host-bg.exe twin when it is next to this program), waits for it to answer, and opens
// the browser through the hand-off.
func (a *app) startBackground(root string, noBrowser bool, uiPort int) int {
	ctx := a.ctx
	if _, _, err := api.Handoff(ctx, root); err == nil {
		fmt.Fprintln(a.errw, "ikemen-host is already running for "+root)
		if noBrowser {
			return 0
		}
		return a.openRunning(root, false)
	}
	exe := a.env.Exe
	if runtime.GOOS == "windows" {
		if bg := filepath.Join(filepath.Dir(exe), "ikemen-host-bg.exe"); fileExists(bg) {
			exe = bg
		}
	}
	args := []string{"--data", root, "run", "--no-browser"}
	if uiPort != 0 {
		args = append(args, "--ui-port", strconv.Itoa(uiPort))
	}
	cmd := exec.Command(exe, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return a.fail(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	deadline := time.Now().Add(60 * time.Second)
	for {
		hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, _, err := api.Handoff(hctx, root)
		cancel()
		if err == nil {
			break
		}
		select {
		case <-done:
			return a.fail(errors.New("the background supervisor stopped while starting; see logs/supervisor.log in the data folder"))
		default:
		}
		if time.Now().After(deadline) {
			return a.fail(errors.New("the background supervisor did not answer within a minute; see logs/supervisor.log"))
		}
		time.Sleep(300 * time.Millisecond)
	}
	fmt.Fprintln(a.errw, "IKEMEN Server Host runs in the background for "+root+". Stop it with: ikemen-host quit")
	if noBrowser {
		return 0
	}
	// The supervisor runs: a browser that cannot be opened (a server over SSH, no desktop) is
	// not a failure of this command.
	if a.openRunning(root, false) != 0 {
		fmt.Fprintln(a.errw, "Open it later with: ikemen-host open (or ikemen-host open --print)")
	}
	return 0
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
