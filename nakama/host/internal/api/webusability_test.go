package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// postKeyForm posts a multipart key request (files as file parts, the rest as fields).
func (e *testEnv) postKeyForm(path string, files map[string][]byte, fields map[string]string) (int, map[string]any) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for name, b := range files {
		fw, _ := mw.CreateFormFile(name, name+".ikkey")
		fw.Write(b)
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "http://127.0.0.1"+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

// U3: after a new root key that the zips in players' hands don't ship, GET /api/key says the
// renewal needs the recovery key, a renewal or replacement without it answers
// "recovery_cosign" (the Keys page recognises that code), and one with the recovery file
// sent as the Keys page sends it (multipart recovery_file, recovery_passphrase) passes.
func TestRenewalAfterNewRootNeedsRecovery(t *testing.T) {
	e := newEnv(t, false)
	creatorSetup(t, e)
	const rootPass, recPass, newPass = "creator-test-pass-1", "creator-test-pass-2", "creator-test-pass-3"
	// creatorSetup keeps its recovery file to itself: swap in one this test holds.
	recPub, recFile, err := store.NewRecoveryKey(recPass)
	if err != nil {
		t.Fatal(err)
	}
	ck, err := e.st.LoadCreatorKeys()
	if err != nil || len(ck.Recovery) != 1 {
		t.Fatalf("creator keys: %+v %v", ck, err)
	}
	ck.Recovery = []string{hostproto.FormatPublicKey(recPub)}
	if err := e.st.SaveCreatorKeys(ck); err != nil {
		t.Fatal(err)
	}
	if code, m := e.do("GET", "/api/key", nil); code != 200 || m["renew_needs_recovery"] != false {
		t.Fatalf("key info before a new root: %d %v", code, m)
	}

	root, err := e.st.UnlockRoot(rootPass, nil)
	if err != nil {
		t.Fatal(err)
	}
	newRoot, err := creator.AddRoot(e.st, []*store.Unlocked{root}, newPass)
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	// The old root is still the one on this computer: it is shipped, so no co-signature yet.
	if _, m := e.do("GET", "/api/key", nil); m["renew_needs_recovery"] != false {
		t.Fatalf("key info with the shipped root kept here: %v", m)
	}
	// The new root replaces it on this computer.
	if err := e.st.ImportRootKey(newRoot); err != nil {
		t.Fatal(err)
	}
	if _, m := e.do("GET", "/api/key", nil); m["renew_needs_recovery"] != true {
		t.Fatalf("key info after the new root: %v", m)
	}
	for _, p := range []string{"/api/key/delegate", "/api/key/revoke-publishing"} {
		code, m := e.do("POST", p, map[string]any{"passphrase": newPass})
		if code != http.StatusBadRequest || m["error"] != "recovery_cosign" {
			t.Fatalf("%s without the recovery key: %d %v", p, code, m)
		}
	}
	code, m := e.postKeyForm("/api/key/delegate", map[string][]byte{"recovery_file": recFile},
		map[string]string{"passphrase": newPass, "recovery_passphrase": recPass})
	if code != 200 || m["ok"] != true {
		t.Fatalf("renewal with the recovery key: %d %v", code, m)
	}
	code, m = e.postKeyForm("/api/key/revoke-publishing", map[string][]byte{"recovery_file": recFile},
		map[string]string{"passphrase": newPass, "recovery_passphrase": recPass})
	if code != 200 || m["ok"] != true {
		t.Fatalf("replacement with the recovery key: %d %v", code, m)
	}

	// The root kept elsewhere: any unshipped root asks for the recovery key.
	if err := e.st.DeleteLocalRoot(); err != nil {
		t.Fatal(err)
	}
	if _, m := e.do("GET", "/api/key", nil); m["renew_needs_recovery"] != true {
		t.Fatalf("key info without a local root: %v", m)
	}
}

// U8: the key-change advice matches the publisher: the key-change list is served for 7 days
// at most (creator.RepublishAfter), so "a few weeks" gains nothing.
func TestKeyChangeAdviceSaysSevenDays(t *testing.T) {
	if days := int(creator.RepublishAfter.Hours() / 24); days != 7 {
		t.Fatalf("RepublishAfter is %d days; update KeyChangeNote, ui.js keyChangeAdvice and hosting.md", days)
	}
	ui := webJS(t)["ui.js"]
	i := strings.Index(ui, "export function keyChangeAdvice")
	if i < 0 {
		t.Fatal("ui.js has no keyChangeAdvice")
	}
	advice := ui[i:]
	for name, text := range map[string]string{"KeyChangeNote": KeyChangeNote, "keyChangeAdvice": advice} {
		if strings.Contains(text, "few weeks") || !strings.Contains(text, "7 days") {
			t.Errorf("%s does not say 7 days: %q", name, text)
		}
	}
}

// webContains fails unless the script holds each text.
func webContains(t *testing.T, js map[string]string, file string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(js[file], s) {
			t.Errorf("%s does not contain %q", file, s)
		}
	}
}

func webLacks(t *testing.T, js map[string]string, file string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(js[file], s) {
			t.Errorf("%s still contains %q", file, s)
		}
	}
}

// The usability fixes in the page's scripts (F5, U3, U5, U6, U10, U11).
func TestWebUIUsabilityFixes(t *testing.T) {
	js := webJS(t)
	// F5: the switch is checked when the creator's settings are applied automatically.
	webContains(t, js, "dashboard.js", `checkbox({ label: 'Apply the creator\'s new settings automatically', checked: v.autoApply,`)
	webLacks(t, js, "dashboard.js", "new settings by myself")

	// U3: Renew and the stolen-key replacement can send the recovery file.
	webContains(t, js, "dashboard.js",
		"fd.append('recovery_file', coFile.files[0]);", "fd.append('recovery_passphrase', coPass.get());",
		"api.get('/api/key')", "info.renew_needs_recovery", "e.error === 'recovery_cosign'",
		"keyPost((b) => api.post('/api/key/delegate', b))", "keyPost((b) => api.post('/api/key/revoke-publishing', b))")
	// A root backup file given on the page may be a shipped root: only the root kept here lets
	// the page refuse before asking the server.
	webContains(t, js, "dashboard.js", "if (needsRecovery && k.has_root && !withRecovery) throw")

	// U5: the first page stays in the menu once a server exists.
	webContains(t, js, "main.js", "link('#/start', r.any ? 'Set up' : 'Start'")
	webLacks(t, js, "main.js", ": link('#/start', 'Start'")

	// U6: the list-only step sends the list address.
	webContains(t, js, "steps.js", "List address (only if another web host serves the files)", "list_url: lu")

	// U10: the VPS steps name the program by its path; it is not on PATH after unpacking.
	vps := js["steps.js"][strings.Index(js["steps.js"], "export function vpsHelp"):]
	vps = vps[:strings.Index(vps, "\n}\n")]
	bare := regexp.MustCompile(`(^|[ '>])ikemen-host (run|open)\b`)
	if m := bare.FindString(vps); m != "" {
		t.Errorf("vpsHelp runs a bare ikemen-host: %q", m)
	}
	if !strings.Contains(vps, "~/ikemen-host/ikemen-host open --print") {
		t.Error("vpsHelp does not give the program's path for open --print")
	}

	// U11: the dashboard's ports tab tells portsPanel about a VPS.
	webContains(t, js, "dashboard.js", "portsPanel(app, v.id, { kind: publicKind(app.state.host) }",
		"Number(((host || {}).caddy || {}).https_port) === 443 ? 'vps' : ''")
	webLacks(t, js, "dashboard.js", "portsPanel(app, v.id, {}, {}")
	webContains(t, js, "steps.js", "const isVPS = pub.kind === 'vps';")
}

// Host codes: the Regional hosts page has the Host codes and Requests tabs, the code comes
// with Copy and Copy the message and no fingerprint, a request is added only from its report,
// the counts follow the "requests" event, and no user-facing text says "inbox".
func TestHostCodesPage(t *testing.T) {
	js := webJS(t)
	webContains(t, js, "regional.js", "['codes', 'Host codes'], ['requests', 'Requests'], ['invite', 'Invite a host']",
		"await requestsTab(body, app, approvalReport)", "if (o.accept) await o.accept(allow.get());",
		"else await api.post('/api/approve/accept', { code: codeText, allow_names: allow.get() });")
	webContains(t, js, "hostcodes.js", "'Make a host code'", "'Copy the message'", "'How many hosts can use it'",
		"'Valid for (days)'", "value: 30, min: 1, max: 60", "value: 10, min: 1, max: 100",
		"'/api/requests/' + seg(x.request_id) + '/accept', { allow_names: allow, reply_digest: rep.reply_digest || '' }",
		"'/api/requests/' + seg(x.request_id) + '/decline', { reason }",
		"ev.type !== 'requests'", "Host codes need your own web server; use invite codes instead.")
	hc := js["hostcodes.js"]
	if strings.Contains(strings.ToLower(hc), "fingerprint") {
		t.Error("hostcodes.js mentions a fingerprint; host codes need none")
	}
	// Add to the list lives in the approval report only, after Check.
	if strings.Contains(hc, "button('Add to the list'") {
		t.Error("hostcodes.js has its own Add button; a request is added from its approval report")
	}
	webContains(t, js, "dashboard.js", "host_requests_pending", "#/regional/requests", "if (ev.type === 'requests') app.refreshSoon();",
		"'Declined by the creator: '")
	// The only "inbox" is the API's field name inbox_port.
	for _, f := range []string{"hostcodes.js", "regional.js", "dashboard.js"} {
		if strings.Contains(strings.ToLower(strings.ReplaceAll(js[f], "inbox_port", "")), "inbox") {
			t.Errorf("%s says inbox; the page says requests and host code", f)
		}
	}
}

// U11: the VPS signal portsTab reads: only the VPS choice of the public-name step makes Caddy
// listen on 443 itself; a home server keeps 8443 (or the next free port).
func TestOnlyVPSPutsCaddyOn443(t *testing.T) {
	src, err := os.ReadFile("steps_common.go")
	if err != nil {
		t.Fatal(err)
	}
	// Every place that sets 443 must sit in a VPS branch (the public-name step's
	// p.Kind == "vps", or chooseCaddyPort's "case vps:").
	locs := regexp.MustCompile(`(?m)^.*Caddy\.HTTPSPort = 443.*$`).FindAllStringIndex(string(src), -1)
	if len(locs) == 0 {
		t.Fatal("Caddy.HTTPSPort = 443 is never set; a VPS needs it")
	}
	for _, l := range locs {
		before := string(src)[max(0, l[0]-200):l[0]]
		if !strings.Contains(before, `p.Kind == "vps"`) && !strings.Contains(before, "case vps:") {
			t.Fatalf("Caddy.HTTPSPort = 443 is set outside a VPS branch (%q); update dashboard.js publicKind", string(src)[l[0]:l[1]])
		}
	}
	if d := store.DefaultHostConfig(); d.Caddy.HTTPSPort == 443 {
		t.Fatal("the default Caddy port is 443")
	}
}

// U4: the README's manual install list names every module main.lua needs.
func TestReadmeListsEveryModule(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	i := strings.Index(readme, "Install every `.lua` file in `nakama/modules`")
	if i < 0 {
		t.Fatal("README.md: the manual install sentence is gone")
	}
	section := readme[i:]
	if j := strings.Index(section, "\n\nThe individual Lua modules"); j > 0 {
		section = section[:j]
	}
	mods, _ := filepath.Glob(filepath.Join("..", "..", "..", "modules", "*.lua"))
	if len(mods) == 0 {
		t.Fatal("no modules found")
	}
	words := map[int]string{13: "thirteen", 14: "fourteen", 15: "fifteen", 16: "sixteen", 17: "seventeen", 18: "eighteen", 19: "nineteen", 20: "twenty", 21: "twenty-one", 22: "twenty-two", 23: "twenty-three", 24: "twenty-four", 25: "twenty-five"}
	if w := words[len(mods)]; w == "" || !strings.Contains(section, "("+w+" files)") {
		t.Errorf("README.md does not give the module count (%d)", len(mods))
	}
	for _, m := range mods {
		if !strings.Contains(section, "- `"+filepath.Base(m)+"` — ") {
			t.Errorf("README.md's install list leaves out %s", filepath.Base(m))
		}
	}
}

// U9, U7, U10, U6, U5: hosting.md names the page's real buttons and places.
func TestHostingDocMatchesPage(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "hosting.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	js := webJS(t)
	all := strings.Join([]string{js["steps.js"], js["wizard.js"], js["dashboard.js"], js["main.js"]}, "\n")
	for _, stale := range []string{"**Download all**", "**Publish my server list**,", "then **Finish**", "**Finish** opens",
		"the **Steps** list", "on a server's card", "The wizard's first page lets you choose another one",
		"needs that address as its list address", "\nikemen-host run --no-browser", "a few weeks", "go through **Make a server for my game** again"} {
		if strings.Contains(doc, stale) {
			t.Errorf("hosting.md still says %q", stale)
		}
	}
	// Labels the doc names must exist on the page.
	for _, label := range []string{"Download what is missing", "Publish my server list again", "Go to the dashboard", "All steps",
		"Back up now", "Set up", "List address (only if another web host serves the files)", "Make the zip", "Write the game\\'s server file"} {
		if !strings.Contains(all, label) {
			t.Errorf("the page has no %q", label)
		}
		if !strings.Contains(doc, strings.ReplaceAll(label, `\'`, "'")) {
			t.Errorf("hosting.md does not name %q", label)
		}
	}
	// The host code labels the doc names are on the Regional hosts page.
	reg := js["regional.js"] + "\n" + js["hostcodes.js"]
	for _, label := range []string{"Host codes", "Requests", "Make a host code", "Copy the message", "How many hosts can use it",
		"Valid for (days)", "Only these regions (optional)", "Add this region", "Your host codes", "Add to the list", "Decline",
		"Check", "Cancel", "Invite a host"} {
		if !strings.Contains(reg, "'"+label+"'") {
			t.Errorf("the Regional hosts page has no %q", label)
		}
		if !strings.Contains(doc, "**"+label+"**") {
			t.Errorf("hosting.md does not name **%s**", label)
		}
	}
	for _, want := range []string{"`list_url`", "~/ikemen-host/ikemen-host open --print", "--data \"D:\\IkemenHost\"", "`ikemen-host key delegate --recovery f.ikkey`"} {
		if !strings.Contains(doc, want) {
			t.Errorf("hosting.md does not say %q", want)
		}
	}
}
