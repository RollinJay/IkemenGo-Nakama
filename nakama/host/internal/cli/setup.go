package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
)

// cmdSetup runs a setup flow (spec §1.6): from an answers file, or by asking on the terminal.
// It drives the same wizard steps as the web UI (POST /api/wizard/{step}), so both make the
// same servers, keys and files.
func cmdSetup(a *app, args []string) int {
	if len(args) == 0 {
		return a.usageErr("setup")
	}
	sub := args[0]
	fs := a.flags("setup " + sub)
	answersFile := fs.String("answers", "", "answers file (JSON); without it the questions are asked here")
	fingerprint := fs.String("fingerprint", "", "join: the first 12 or more characters of the creator's fingerprint")
	pos, err := parse(fs, args[1:])
	if err != nil {
		return a.usageErr("setup")
	}
	var flow string
	switch sub {
	case "creator":
		flow = api.FlowCreator
	case "creator-external":
		flow = api.FlowExternal
	case "join":
		flow = api.FlowJoin
	default:
		return a.usageErr("setup")
	}
	// setup join takes the invite code as its argument, or no argument for a host code (the
	// answers file's game_folder and host_code, or the questions).
	if len(pos) > 1 || (flow != api.FlowJoin && len(pos) == 1) {
		return a.usageErr("setup")
	}
	var ans api.Answers
	var sec api.Secrets
	if *answersFile != "" {
		b, err := os.ReadFile(*answersFile)
		if err != nil {
			return a.fail(err)
		}
		if ans, err = api.CheckAnswersFile(b); err != nil {
			return a.fail(err)
		}
		// Relative paths in an answers file are relative to the file.
		base := filepath.Dir(*answersFile)
		resolveAnswerPaths(&ans, base)
	}
	if flow == api.FlowJoin {
		if len(pos) == 1 {
			if ans.Invite, err = readCode(pos[0]); err != nil {
				return a.fail(err)
			}
			if *fingerprint != "" {
				ans.FingerprintPrefix = *fingerprint
			}
			ans.JoinMode, ans.GameFolder, ans.HostCode = "", "", ""
		} else {
			// Host for a game: the game folder and the host code.
			if ans.Invite != "" && ans.HostCode == "" {
				return a.fail(errors.New(`the invite code goes on the command line: ikemen-host setup join <code|@file> --fingerprint XXXX-XXXX-XXXX; for a host code, give "game_folder" and "host_code" in the answers file`))
			}
			if *answersFile != "" && (ans.HostCode == "" || ans.GameFolder == "") {
				return a.fail(errors.New(`setup join without an invite code needs "game_folder" (the game's folder or its servers.json) and "host_code" in the answers file`))
			}
			ans.JoinMode, ans.Invite, ans.FingerprintPrefix = api.JoinModeHostCode, "", ""
		}
	}
	if *answersFile == "" {
		if a.env.StdinTTY == nil || !a.env.StdinTTY() {
			return a.fail(errors.New("no terminal to ask the questions on; give --answers"))
		}
		if err := a.interview(flow, &ans); err != nil {
			return a.fail(err)
		}
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	var state api.State
	if err := c.Do(a.ctx, http.MethodGet, "/api/state", nil, &state); err != nil {
		return a.fail(err)
	}
	// When the creator keys exist (a setup run again), no passphrase or key file is needed.
	keysExist := state.Roles.CreatorKeys
	if err := a.readSecrets(flow, keysExist, &ans, &sec); err != nil {
		return a.fail(err)
	}
	if !keysExist {
		if err := checkOutputs(flow, ans); err != nil {
			return a.fail(err)
		}
	}
	results := map[string]api.StepResult{}
	for _, step := range api.FlowSteps[flow] {
		if !wantStep(step, ans) {
			continue
		}
		body, err := stepBody(flow, ans, sec)
		if err != nil {
			return a.fail(err)
		}
		var res api.StepResult
		if err := c.Do(a.ctx, http.MethodPost, "/api/wizard/"+step, body, &res); err != nil {
			return a.fail(fmt.Errorf("%s: %w", step, err))
		}
		results[step] = res
		if !a.json {
			a.printStep(step, res)
		}
		if step == "keys" && res.OK {
			if err := writeKeyFiles(a, ans, res); err != nil {
				return a.fail(err)
			}
		}
		if !res.OK {
			if a.json {
				a.printJSON(results)
			}
			if step == "reply" && ans.JoinMode == api.JoinModeHostCode {
				fmt.Fprintln(a.errw, "Your request could not be sent. Run the same command again later, or make a reply code and send it to the creator yourself: ikemen-host reply <server-id> --consent")
			}
			fmt.Fprintf(a.errw, "Setup stopped at %q. Fix it and run the same command again; finished steps are kept.\n", step)
			return 1
		}
		if step == "reply" && !a.json {
			var d struct {
				Code        string `json:"code"`
				CreatorName string `json:"creator_name"`
				Server      string `json:"server"`
			}
			remarshal(res.Data, &d)
			if d.Code != "" {
				fmt.Fprintf(a.out, "\nReply code (send it to %s):\n%s\n\n", d.CreatorName, d.Code)
			} else {
				fmt.Fprintf(a.out, "\nYour request was sent. %s will look at it; see it with: ikemen-host request-status %s\n\n", d.CreatorName, d.Server)
			}
		}
	}
	if a.json {
		a.printJSON(results)
		return 0
	}
	if !c.Remote() {
		fmt.Fprintln(a.out, "Setup is done. Start the servers with: ikemen-host run")
	} else {
		fmt.Fprintln(a.out, "Setup is done.")
	}
	return 0
}

// wantStep skips the optional steps the answers do not ask for.
func wantStep(step string, a api.Answers) bool {
	switch step {
	case "game":
		return a.GameDir != ""
	case "profile":
		return a.GameDir != "" && (bv(a.WriteGameProfile) || bv(a.AddMenuItems) || bv(a.LocalProfile))
	case "zip":
		return a.GameDir != "" && a.Zip != nil
	case "autostart":
		return a.Autostart != nil
	case "ranking":
		return true
	}
	return true
}

func bv(p *bool) bool { return p != nil && *p }

// stepBody is the answers plus the flow and the secrets, as one JSON object.
func stepBody(flow string, ans api.Answers, sec api.Secrets) (map[string]any, error) {
	b, err := json.Marshal(ans)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	m["flow"] = flow
	if sec.Token != "" {
		m["token"] = sec.Token
	}
	if sec.RootPassphrase != "" {
		m["root_passphrase"] = sec.RootPassphrase
	}
	if sec.RecoveryPassphrase != "" {
		m["recovery_passphrase"] = sec.RecoveryPassphrase
	}
	return m, nil
}

func remarshal(in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func (a *app) printStep(step string, res api.StepResult) {
	fmt.Fprintf(a.out, "== %s\n", step)
	for _, c := range res.Checks {
		mark := "ok  "
		switch {
		case !c.OK:
			mark = "FAIL"
		case c.Warn:
			mark = "warn"
		}
		line := fmt.Sprintf("  [%s] %s", mark, c.Label)
		if c.Detail != "" {
			line += ": " + c.Detail
		}
		fmt.Fprintln(a.out, line)
	}
}

// resolveAnswerPaths makes the answers file's relative paths relative to its folder.
func resolveAnswerPaths(ans *api.Answers, base string) {
	abs := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	abs(&ans.GameDir)
	abs(&ans.GameFolder)
	abs(&ans.Public.TokenFile)
	abs(&ans.RootKey.BackupOut)
	abs(&ans.RootKey.PassphraseFile)
	abs(&ans.RecoveryKey.Out)
	abs(&ans.RecoveryKey.PassphraseFile)
	for k, v := range ans.ProgramPaths {
		abs(&v)
		ans.ProgramPaths[k] = v
	}
	if ans.Existing != nil {
		abs(&ans.Existing.NakamaYAML)
		abs(&ans.Existing.ModulesDir)
		abs(&ans.Existing.ExportDir)
	}
	if ans.Zip != nil {
		abs(&ans.Zip.AndroidAPK)
		abs(&ans.Zip.OutDir)
	}
}

// readSecrets reads the token and passphrases from the files the answers name, or asks for
// them on the terminal.
func (a *app) readSecrets(flow string, keysExist bool, ans *api.Answers, sec *api.Secrets) error {
	var err error
	if ans.Public.TokenFile != "" {
		if sec.Token, err = readSecretFile(ans.Public.TokenFile); err != nil {
			return fmt.Errorf("public.token_file: %w", err)
		}
	}
	if ans.Public.Kind == "duckdns" && sec.Token == "" && a.env.StdinTTY != nil && a.env.StdinTTY() {
		if sec.Token, err = a.passphrase("", "DuckDNS token (Enter to keep the stored one)", false); err != nil {
			return err
		}
	}
	if flow == api.FlowJoin || keysExist {
		return nil
	}
	if sec.RootPassphrase == "" {
		if sec.RootPassphrase, err = a.passphrase(ans.RootKey.PassphraseFile, "Root key passphrase (12 or more characters)", ans.RootKey.PassphraseFile == ""); err != nil {
			return err
		}
	}
	if !ans.RecoveryKey.Skip && sec.RecoveryPassphrase == "" {
		if sec.RecoveryPassphrase, err = a.passphrase(ans.RecoveryKey.PassphraseFile, "Recovery key passphrase (12 or more characters)", ans.RecoveryKey.PassphraseFile == ""); err != nil {
			return err
		}
	}
	return nil
}

// checkOutputs refuses, before anything is made, key outputs that are missing or exist.
func checkOutputs(flow string, ans api.Answers) error {
	if flow == api.FlowJoin {
		return nil
	}
	if ans.RootKey.BackupOut == "" {
		return errors.New("root_key.backup_out is required: the backup copy of the root key (keep it safe)")
	}
	if !ans.RecoveryKey.Skip && ans.RecoveryKey.Out == "" {
		return errors.New("recovery_key.out is required (or recovery_key.skip with skip_understood)")
	}
	for _, p := range []string{ans.RootKey.BackupOut, ans.RecoveryKey.Out} {
		if p == "" {
			continue
		}
		if err := checkKeyOut(p); err != nil {
			return err
		}
	}
	return nil
}

// checkKeyOut refuses a key file output that exists or whose folder cannot be written, before
// the key is made: the recovery key's file (and, when it is not kept on disk, the root key's)
// exists only in the answer of the key operation, so a failed write afterwards would lose it.
func checkKeyOut(path string) error {
	if fileExists(path) {
		return fmt.Errorf("%s exists; choose a new file name (a key file is never overwritten)", path)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%s: the folder cannot be made: %w", path, err)
	}
	f, err := os.CreateTemp(dir, ".ikemen-host-write-test-*")
	if err != nil {
		return fmt.Errorf("%s: the folder cannot be written: %w", path, err)
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}

// writeKeyFiles saves the root backup and the recovery file the keys step answered with.
func writeKeyFiles(a *app, ans api.Answers, res api.StepResult) error {
	var d struct {
		Fingerprint  string `json:"fingerprint"`
		RootFile     []byte `json:"root_file"`
		RecoveryFile []byte `json:"recovery_file"`
	}
	if err := remarshal(res.Data, &d); err != nil {
		return err
	}
	if len(d.RootFile) > 0 {
		if err := writeNewFile(ans.RootKey.BackupOut, d.RootFile); err != nil {
			return fmt.Errorf("root key backup: %w", err)
		}
		fmt.Fprintln(a.errw, "Root key backup saved to "+ans.RootKey.BackupOut)
	}
	if len(d.RecoveryFile) > 0 {
		if err := writeNewFile(ans.RecoveryKey.Out, d.RecoveryFile); err != nil {
			return fmt.Errorf("recovery key: %w", err)
		}
		fmt.Fprintln(a.errw, "Recovery key saved to "+ans.RecoveryKey.Out+". Move it somewhere other than this computer.")
	}
	if d.Fingerprint != "" && !a.json {
		fmt.Fprintf(a.out, "Your fingerprint: %s\nTell it to regional hosts another way (voice, a different app); their app asks for the first 12 characters.\n", d.Fingerprint)
	}
	return nil
}

// writeNewFile writes a key file that must not exist yet, readable only by the user.
func writeNewFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// interview asks the setup questions on the terminal (spec §1.6 "terminal Q&A").
func (a *app) interview(flow string, ans *api.Answers) error {
	var err error
	str := func(p *string, prompt, def string) {
		if err != nil {
			return
		}
		if *p != "" {
			def = *p
		}
		*p, err = a.ask(prompt, def)
	}
	yes := func(p **bool, prompt string, def bool) {
		if err != nil {
			return
		}
		var v bool
		v, err = a.askYes(prompt, def)
		*p = &v
	}
	fmt.Fprintln(a.errw, "Answer each question; press Enter to take the value in [brackets].")
	switch flow {
	case api.FlowJoin:
		if ans.JoinMode == api.JoinModeHostCode {
			str(&ans.GameFolder, "The game's folder (full path; or its data/online/servers.json)", "")
			str(&ans.HostCode, "The host code the game's creator gave you (HOST-XXXX-XXXX-XXXX)", "")
		} else {
			str(&ans.FingerprintPrefix, "The creator's fingerprint (at least the first 12 characters, sent to you another way)", "")
		}
		str(&ans.Operator, "Your public name, shown to players and the creator", "")
		if ans.JoinMode == api.JoinModeHostCode {
			str(&ans.Region, "Region id (us-west, us-east, eu, sa, asia, oce or your own, if the host code allows it)", "")
		} else {
			str(&ans.Region, "Region id (leave empty for the invite's)", "")
		}
		a.askPublic(ans, &err)
		if err == nil {
			var ok bool
			ok, err = a.askYes("Your server's address (and so this connection's public IP) will be listed for every player of the game; players' games will contact it to measure ping. Agree", false)
			ans.PublishConsent = ok
		}
		yes(&ans.Relay, "Run the UDP relay (helps players who can't connect directly; needs a UDP forward)", true)
		yes(&ans.Autostart, "Start with this computer", false)
		return err
	case api.FlowCreator, api.FlowExternal:
		str(&ans.GameDir, "Game folder (full path; empty to skip the game folder steps)", "")
		str(&ans.Game, "Game id (lower-case letters, digits, _)", "")
		str(&ans.Build, "Build (change it whenever the game's content or engine changes)", "")
		str(&ans.Title, "Title (shown to players)", "")
		str(&ans.CreatorName, "Your public name", "")
		str(&ans.Region, "Your server's region (us-west, us-east, eu, sa, asia, oce or your own)", "us-west")
	}
	if flow == api.FlowCreator {
		a.askPublic(ans, &err)
		yes(&ans.Relay, "Run the UDP relay (helps players who can't connect directly; needs a UDP forward)", true)
		yes(&ans.Autostart, "Start with this computer", false)
	} else {
		if ans.Existing == nil {
			ans.Existing = &creator.ExternalAnswers{}
		}
		e := ans.Existing
		str(&e.PublicHost, "Your existing server's public host name", "")
		str(&e.ServerKey, "Its server key (public; from servers.json)", "")
		str(&e.NakamaYAML, "Its Nakama config file, to import the ranking (full path; empty to skip)", "")
		str(&e.NakamaVersion, "Its Nakama version", "3.41.0")
		str(&e.ExportDir, "Export folder for servers.json and info.json (empty: the data folder's public/export)", "")
	}
	str(&ans.RootKey.BackupOut, "Where to save the root key's backup copy (a full file path, e.g. on a USB stick)", "")
	str(&ans.RecoveryKey.Out, "Where to save the recovery key (a full file path, NOT on this computer if you can)", "")
	if ans.GameDir != "" {
		yes(&ans.WriteGameProfile, "Write the game's servers.json (your server and the signed list)", true)
		yes(&ans.AddMenuItems, "Add missing online menu items to the screenpack (a backup is kept)", false)
	}
	return err
}

// askPublic asks for the public name.
func (a *app) askPublic(ans *api.Answers, errp *error) {
	if *errp != nil {
		return
	}
	p := &ans.Public
	kind, err := a.ask("Public name: duckdns, domain or vps", "duckdns")
	if err != nil {
		*errp = err
		return
	}
	p.Kind = kind
	switch kind {
	case "duckdns":
		if p.Name, err = a.ask("DuckDNS name (without .duckdns.org)", p.Name); err == nil {
			p.Sub, err = a.ask("Sub-name (optional; gives <sub>.<name>.duckdns.org)", p.Sub)
		}
	default:
		p.Host, err = a.ask("Host name (with an A record pointing at this server)", p.Host)
	}
	*errp = err
}
