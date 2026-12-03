// Package cli is ikemen-host's command line (spec §1.6): the supervisor (run), the setup flows
// from answers files or terminal questions, and one command for every action of the web UI.
// While a supervisor runs for the data folder, commands talk to it through its local API (the
// HMAC hand-off of spec §2.4.6); otherwise they open the data folder themselves and call the
// same API in this process.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// Env is the program's surroundings, replaced in tests.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Version        string
	// Desktop is the ikemen-host.desktop template (install-desktop).
	Desktop []byte
	// OpenBrowser opens a URL in the user's browser.
	OpenBrowser func(url string) error
	// StdoutTTY and StdinTTY tell whether the terminal is there (token-bearing URLs are printed
	// only to a terminal; passphrases are asked only on one).
	StdoutTTY, StdinTTY func() bool
	// StdinFile is the terminal to turn echo off on while a passphrase is typed (nil: none).
	StdinFile *os.File
	// Exe is this program's path (background start, the -bg twin's name).
	Exe string
}

// DefaultEnv is the real terminal, browser and program.
func DefaultEnv(version string, desktop []byte) Env {
	exe, _ := os.Executable()
	return Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Version: version, Desktop: desktop,
		OpenBrowser: openBrowser, StdoutTTY: func() bool { return isTerminal(os.Stdout) },
		StdinTTY: func() bool { return isTerminal(os.Stdin) }, StdinFile: os.Stdin, Exe: exe}
}

// app is one command run.
type app struct {
	env  Env
	data string
	json bool
	out  io.Writer
	errw io.Writer
	in   *bufio.Reader
	// ctx ends on Ctrl-C / SIGTERM for long commands.
	ctx context.Context
}

type command struct {
	run   func(a *app, args []string) int
	usage string
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"run":             {cmdRun, "run [--no-browser] [--background] [--ui-port N]"},
		"open":            {cmdOpen, "open [--print]"},
		"quit":            {cmdQuit, "quit"},
		"setup":           {cmdSetup, "setup creator|creator-external [--answers f.json] | setup join <code|@file> --fingerprint XXXX-XXXX-XXXX [--answers f.json] | setup join [--answers f.json with game_folder and host_code]"},
		"request-status":  {cmdRequestStatus, "request-status <server-id> [--send]"},
		"backup":          {cmdBackup, "backup <server-id>"},
		"replace-creator": {cmdReplaceCreator, "replace-creator <server-id> <code|@file> --fingerprint <all 16 characters> [--confirm REPLACE]"},
		"status":          {cmdStatus, "status"},
		"start":           {cmdServers("start"), "start [server-id|all]"},
		"stop":            {cmdServers("stop"), "stop [server-id|all]"},
		"restart":         {cmdServers("restart"), "restart [server-id|all]"},
		"logs":            {cmdLogs, "logs <server-id> <postgres|nakama|caddy|relay|ddns|supervisor|host> [-n 200] [-f]"},
		"programs":        {cmdPrograms, "programs list | install [nakama|postgresql|caddy|all] [--version v] | use <program> <path>"},
		"ranking":         {cmdRanking, "ranking describe [--server id] | check <file.json> [--server id] | set <server-id> --ranking f.json [--rules r.json] [--no-publish]"},
		"ranked-reset":    {cmdRankedReset, `ranked-reset <server-id> --game <game> --confirm "RESET <game>"`},
		"ports":           {cmdPorts, "ports [--server id] [--upnp on|off] [--check]"},
		"autostart":       {cmdAutostart, "autostart on|off|status"},
		"invite":          {cmdInvite, "invite create [--server id] --region r [--label l] [--note n] [--days 14] [--unlocked] [--out f.ikinvite] | list | revoke <invite-id>"},
		"approve":         {cmdApprove, "approve <code|@file> [--yes] [--allow-name]"},
		"hostcode":        {cmdHostCode, "hostcode new [--server id] [--note n] [--uses 10] [--days 30] [--region id[:label]]... | list | cancel <id>"},
		"requests":        {cmdRequests, "requests list | check <id> | accept <id> [--allow-name] | decline <id> [--reason r]"},
		"hosts":           {cmdHosts, "hosts list | pause|resume|remove <server-id>"},
		"publish":         {cmdPublish, "publish [--export-dir dir]"},
		"reply":           {cmdReply, "reply <server-id> [--consent]"},
		"apply-pending":   {cmdApplyPending, "apply-pending <server-id> [--review] [--accept-custom-modules]"},
		"game":            {cmdGame, "game inspect|write-profile|write-local-profile|add-menu-items|install-engine|zip --dir <game folder> [...]"},
		"key":             {cmdKey, "key fingerprint | delegate [--days 120] [--recovery f.ikkey] | backup --out root.ikkey | import root.ikkey | recovery --out f.ikkey | add-root --out new.ikkey [--recovery f.ikkey] | recover --recovery f.ikkey [--revoke key]... [--new-root --out f.ikkey] | revoke-publishing [--recovery f.ikkey]"},
		"version":         {cmdVersion, "version"},
		"install-desktop": {cmdInstallDesktop, "install-desktop"},
		"modules":         {cmdModules, "modules bundle --out <dir>"},
	}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "IKEMEN Server Host: run servers for an IKEMEN GO game.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage: ikemen-host [--data <dir>] [--json] <command> [...]")
	fmt.Fprintln(w, "  ikemen-host                   start the supervisor and open the browser (or open the running one)")
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintln(w, "  ikemen-host "+commands[n].usage)
	}
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Passphrases are read from the terminal or a --passphrase-file; secrets in answers files are given only as *_file paths.")
}

// Main runs the command line and returns the exit code.
func Main(args []string, env Env) int {
	a := &app{env: env, out: env.Stdout, errw: env.Stderr, in: bufio.NewReader(env.Stdin), ctx: context.Background()}
	configure(env.Version)
	// Global flags before the command.
	for len(args) > 0 {
		switch arg := args[0]; {
		case arg == "--json" || arg == "-json":
			a.json = true
			args = args[1:]
		case arg == "--data" || arg == "-data":
			if len(args) < 2 {
				fmt.Fprintln(a.errw, "--data needs a folder")
				return 2
			}
			a.data, args = args[1], args[2:]
		case strings.HasPrefix(arg, "--data="):
			a.data, args = strings.TrimPrefix(arg, "--data="), args[1:]
		case arg == "-h" || arg == "--help" || arg == "help":
			usage(a.out)
			return 0
		case arg == "--version":
			return cmdVersion(a, nil)
		default:
			goto done
		}
	}
done:
	if len(args) == 0 {
		return cmdRun(a, []string{"--default"})
	}
	c, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(a.errw, "unknown command %q\n\n", args[0])
		usage(a.errw)
		return 2
	}
	return c.run(a, args[1:])
}

// configure sets the program-wide settings of the host flows.
func configure(version string) {
	if version != "" {
		publicinfo.AppVersion = version
	}
	regional.EmbeddedModules = ikemenmodules.FS
	regional.HTTPClient = SafeClient
	regional.ForkClient = &http.Client{}
}

// flags returns a flag set for a command that also takes the global flags.
func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.errw)
	fs.StringVar(&a.data, "data", a.data, "data folder")
	fs.BoolVar(&a.json, "json", a.json, "machine output (JSON)")
	return fs
}

// parse parses flags that may come before, between or after the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// strList is a repeatable string flag.
type strList []string

func (l *strList) String() string     { return strings.Join(*l, ",") }
func (l *strList) Set(v string) error { *l = append(*l, v); return nil }

// root is the data folder: --data, else the per-OS default (spec §4.1).
func (a *app) root() (string, error) {
	if a.data != "" {
		return filepath.Abs(a.data)
	}
	return store.DefaultRoot()
}

// client returns an API client: the running supervisor's, or this process's own over the
// data folder (closed by the returned function).
func (a *app) client() (*api.Client, func(), error) {
	root, err := a.root()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(root)
	if errors.Is(err, store.ErrLocked) {
		c, err := api.Dial(a.ctx, root)
		if err != nil {
			return nil, nil, fmt.Errorf("the data folder is in use, but its supervisor does not answer: %w", err)
		}
		return c, c.Close, nil
	}
	if err != nil {
		return nil, nil, err
	}
	sup := supervisor.New(st, nil)
	flog := api.NewFlowLog(st, sup.Redact, nil)
	srv := api.New(api.Config{Store: st, Sup: sup, Live: false, Version: a.env.Version, SafeClient: SafeClient,
		ForkClient: regional.ForkClient, OS: api.RealOS(), Logf: flog.Logf})
	setFlowLogs(srv.Logf)
	return api.NewLocalClient(srv.LocalHandler()), func() { flog.Close(); st.Close() }, nil
}

func setFlowLogs(f func(string, ...any)) {
	creator.Log, regional.Log, publicinfo.Log = f, f, f
}

// call is client + Do + close, for one-request commands.
func (a *app) call(method, path string, in, out any) error {
	c, done, err := a.client()
	if err != nil {
		return err
	}
	defer done()
	return c.Do(a.ctx, method, path, in, out)
}

// fail prints an error and returns exit code 1.
func (a *app) fail(err error) int {
	var e *api.Error
	if errors.As(err, &e) && e.Detail != "" {
		fmt.Fprintln(a.errw, "error: "+e.Detail)
	} else {
		fmt.Fprintln(a.errw, "error: "+err.Error())
	}
	return 1
}

func (a *app) usageErr(name string) int {
	fmt.Fprintln(a.errw, "usage: ikemen-host "+commands[name].usage)
	return 2
}

// printJSON writes v as indented JSON.
func (a *app) printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(a.errw, err)
		return
	}
	a.out.Write(append(b, '\n'))
}

// result prints v as JSON with --json, else calls human.
func (a *app) result(v any, human func()) {
	if a.json {
		a.printJSON(v)
		return
	}
	human()
}

// readCode reads a code given as text or as @file.
func readCode(arg string) (string, error) {
	if f, ok := strings.CutPrefix(arg, "@"); ok {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	return strings.TrimSpace(arg), nil
}

// readSecretFile reads a passphrase or token file, without its final line break.
func readSecretFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimRight(string(b), "\r\n")
	if strings.ContainsAny(s, "\r\n") {
		return "", fmt.Errorf("%s holds more than one line", path)
	}
	return s, nil
}

// readLine reads one line of input.
func (a *app) readLine() (string, error) {
	s, err := a.in.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// passphrase reads a passphrase from file, else from the terminal without echo (twice with
// confirm). It never comes from a command-line argument.
func (a *app) passphrase(file, prompt string, confirm bool) (string, error) {
	if file != "" {
		return readSecretFile(file)
	}
	if a.env.StdinTTY == nil || !a.env.StdinTTY() {
		return "", fmt.Errorf("%s: no terminal to ask on; give it with a passphrase file", prompt)
	}
	read := func(p string) (string, error) {
		fmt.Fprint(a.errw, p+": ")
		var s string
		var err error
		if a.env.StdinFile != nil {
			s, err = withoutEcho(a.env.StdinFile, a.readLine)
		} else {
			s, err = a.readLine()
		}
		fmt.Fprintln(a.errw)
		return s, err
	}
	s, err := read(prompt)
	if err != nil {
		return "", err
	}
	if confirm {
		again, err := read(prompt + " (again)")
		if err != nil {
			return "", err
		}
		if again != s {
			return "", errors.New("the two passphrases differ")
		}
	}
	return s, nil
}

// ask asks a question on the terminal; an empty answer takes def.
func (a *app) ask(prompt, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(a.errw, "%s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(a.errw, "%s: ", prompt)
	}
	s, err := a.readLine()
	if err != nil {
		return "", err
	}
	if s = strings.TrimSpace(s); s == "" {
		return def, nil
	}
	return s, nil
}

// askYes asks a yes/no question.
func (a *app) askYes(prompt string, def bool) (bool, error) {
	d := "y/N"
	if def {
		d = "Y/n"
	}
	s, err := a.ask(prompt+" ("+d+")", "")
	if err != nil {
		return false, err
	}
	switch strings.ToLower(s) {
	case "":
		return def, nil
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

func (a *app) stdoutTTY() bool { return a.env.StdoutTTY != nil && a.env.StdoutTTY() }

// isBackgroundExe tells whether this is the Windows ikemen-host-bg.exe build (no console).
func isBackgroundExe(exe string) bool {
	base := strings.ToLower(filepath.Base(exe))
	base = strings.TrimSuffix(base, ".exe")
	return strings.HasSuffix(base, "-bg")
}

func cmdVersion(a *app, _ []string) int {
	v := map[string]string{"version": a.env.Version, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH}
	a.result(v, func() {
		fmt.Fprintf(a.out, "ikemen-host %s (%s, %s/%s)\n", a.env.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	})
	return 0
}
