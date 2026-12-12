package room

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

// A community that plays a lot can have a relay of its own: the service of
// cloudflare/, on a Cloudflare account of its own, so that its rooms use
// that account's free traffic (turn.go). RelaySetup puts it there with
// Cloudflare's API, as setup.sh does with Cloudflare's program, so that
// the games can do it for a player who only made an account and a token.

//go:embed cloudflare/worker.js
var relayWorker []byte

//go:embed cloudflare/wrangler.jsonc
var relayWrangler []byte

// RelayPermissions are what the token needs, as Cloudflare's dashboard names
// them.
var RelayPermissions = []string{"Account · Workers Scripts · Edit", "Account · Cloudflare Realtime · Edit", "Account · Account Analytics · Read"}

// RelaySetup puts a relay of one's own on a Cloudflare account.
type RelaySetup struct {
	// Token is an API token of the account, with RelayPermissions. The
	// relay keeps it, to read how much it was used.
	Token string
	// Account is the account's ID; "": the token's first.
	Account string
	// Name is the Worker's; "": nakama-room-relay.
	Name string
	// Say hears what is being done.
	Say func(step string)
	// OldKeys is asked, when the relay was set up before, whether to remove
	// the n keys for Cloudflare's TURN server that it no longer uses. Each
	// setup makes a new one, and a relay can stop only the passwords of its
	// own; but removing them ends the matches that use them now. nil: kept.
	OldKeys func(n int) bool

	api   string                                     // for tests
	reach func(ctx context.Context, url string) bool // whether the relay answers
}

// workerName: what a Worker may be called, which is also part of its address.
var workerName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Run sets it up, and returns its address, and whether it answers yet:
// a new workers.dev address may take a few minutes.
func (s RelaySetup) Run(ctx context.Context) (url string, ready bool, err error) {
	var key struct {
		UID    string `json:"uid"`
		Secret string `json:"secret"`
	}
	uploaded := false
	defer func() {
		// A key that no relay got is of no use.
		if err != nil && key.UID != "" && !uploaded {
			c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = s.call(c, "DELETE", "/accounts/"+s.Account+"/calls/turn_keys/"+key.UID, nil, nil, RelayPermissions[1])
		}
	}()
	if s.api == "" {
		s.api = "https://api.cloudflare.com/client/v4"
	}
	if s.reach == nil {
		s.reach = relayAnswers
	}
	if s.Name == "" {
		s.Name = "nakama-room-relay"
	}
	if !workerName.MatchString(s.Name) {
		return "", false, errors.New("the name may have small letters, digits and dashes")
	}
	s.Token = strings.TrimSpace(s.Token)
	if s.Token == "" || len(s.Token) > 400 || strings.ContainsAny(s.Token, " \t\r\n") {
		return "", false, errors.New("that is not a Cloudflare API token")
	}
	say := func(step string) {
		if s.Say != nil {
			s.Say(step)
		}
	}
	var conf struct {
		Date     string `json:"compatibility_date"`
		Triggers struct {
			Crons []string `json:"crons"`
		} `json:"triggers"`
		Vars map[string]string `json:"vars"`
	}
	if err := json.Unmarshal(regexp.MustCompile(`\s//[^\n]*`).ReplaceAll(relayWrangler, nil), &conf); err != nil {
		return "", false, err
	}

	say("Checking the token")
	var accounts []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := s.call(ctx, "GET", "/accounts?per_page=50", nil, &accounts, "any"); err != nil {
		return "", false, err
	}
	account := ""
	for _, a := range accounts {
		if s.Account == "" || a.ID == s.Account {
			account = a.ID
			break
		}
	}
	if account == "" {
		return "", false, errors.New("the token is not for any Cloudflare account; make it with Account Resources: Include, your account")
	}
	s.Account = account
	base := "/accounts/" + account

	say("Making a key for Cloudflare's TURN server")
	if err := s.call(ctx, "POST", base+"/calls/turn_keys", map[string]string{"name": s.Name}, &key, RelayPermissions[1]); err != nil {
		return "", false, err
	}
	if key.UID == "" || key.Secret == "" {
		return "", false, errors.New("Cloudflare made no TURN key")
	}

	say("Finding the account's workers.dev address")
	var sub struct {
		Subdomain string `json:"subdomain"`
	}
	if err := s.call(ctx, "GET", base+"/workers/subdomain", nil, &sub, RelayPermissions[0]); err != nil || sub.Subdomain == "" {
		var refused relayRefusal
		if errors.As(err, &refused) && refused.permission {
			return "", false, err
		}
		// There is none yet: one that says nothing about whose it is.
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		name := "rooms-"
		for _, c := range b {
			name += string("abcdefghijklmnopqrstuvwxyz0123456789"[int(c)%36])
		}
		if err := s.call(ctx, "PUT", base+"/workers/subdomain", map[string]string{"subdomain": name}, &sub, RelayPermissions[0]); err != nil {
			return "", false, err
		}
	}

	say("Putting the relay on the account")
	bindings := []map[string]string{{"type": "durable_object_namespace", "name": "GATE", "class_name": "Gate"}}
	for name, value := range conf.Vars {
		bindings = append(bindings, map[string]string{"type": "plain_text", "name": name, "text": value})
	}
	for name, value := range map[string]string{"ACCOUNT_ID": account, "TURN_KEY_ID": key.UID, "TURN_KEY_TOKEN": key.Secret, "ANALYTICS_TOKEN": s.Token} {
		bindings = append(bindings, map[string]string{"type": "secret_text", "name": name, "text": value})
	}
	meta := map[string]any{
		"main_module":        "worker.js",
		"compatibility_date": conf.Date,
		"bindings":           bindings,
		"logpush":            false,
		"observability":      map[string]bool{"enabled": false}, // nothing about who asked is kept
	}
	// The first time, the relay's storage is made; after that, it is there.
	for i, migrations := range []any{
		map[string]any{"new_tag": "v1", "new_sqlite_classes": []string{"Gate"}},
		map[string]any{"old_tag": "v1", "new_tag": "v1"},
		nil,
	} {
		if migrations == nil {
			delete(meta, "migrations")
		} else {
			meta["migrations"] = migrations
		}
		body, kind := relayUpload(meta)
		err = s.call(ctx, "PUT", base+"/workers/scripts/"+s.Name, relayBody{body, kind}, nil, RelayPermissions[0])
		var refused relayRefusal
		if err == nil || !errors.As(err, &refused) || refused.permission || i == 2 {
			break
		}
	}
	if err != nil {
		return "", false, err
	}
	uploaded = true
	crons := []map[string]string{}
	for _, c := range conf.Triggers.Crons {
		crons = append(crons, map[string]string{"cron": c})
	}
	if err := s.call(ctx, "PUT", base+"/workers/scripts/"+s.Name+"/schedules", crons, nil, RelayPermissions[0]); err != nil {
		return "", false, err
	}
	if err := s.call(ctx, "POST", base+"/workers/scripts/"+s.Name+"/subdomain", map[string]bool{"enabled": true, "previews_enabled": false}, nil, RelayPermissions[0]); err != nil {
		return "", false, err
	}
	url = "https://" + s.Name + "." + sub.Subdomain + ".workers.dev/"
	s.tidy(ctx, base, key.UID, say)

	say("Waiting for it to answer")
	for until := time.Now().Add(3 * time.Minute); ctx.Err() == nil && time.Now().Before(until); {
		if s.reach(ctx, url) {
			return url, true, nil
		}
		sleep(ctx, 5*time.Second)
	}
	return url, false, ctx.Err()
}

// tidy offers to remove the relay's keys from before, which it no longer
// uses. Not managing to is no reason for the setup to fail.
func (s RelaySetup) tidy(ctx context.Context, base, uses string, say func(string)) {
	if s.OldKeys == nil {
		return
	}
	var keys []struct {
		UID  string `json:"uid"`
		Name string `json:"name"`
	}
	if s.call(ctx, "GET", base+"/calls/turn_keys", nil, &keys, RelayPermissions[1]) != nil {
		return
	}
	var old []string
	for _, k := range keys {
		if k.Name == s.Name && k.UID != uses && k.UID != "" && !strings.ContainsAny(k.UID, "/?#") {
			old = append(old, k.UID)
		}
	}
	if len(old) == 0 || !s.OldKeys(len(old)) {
		return
	}
	say("Removing the old keys")
	kept := 0
	for _, uid := range old {
		if s.call(ctx, "DELETE", base+"/calls/turn_keys/"+uid, nil, nil, RelayPermissions[1]) != nil {
			kept++
		}
	}
	if kept > 0 {
		say(fmt.Sprintf("Cloudflare kept %d of them; they can be removed on its dashboard, under Realtime, TURN Server", kept))
	}
}

type relayBody struct {
	b    []byte
	kind string
}

func relayUpload(meta map[string]any) ([]byte, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	m, _ := json.Marshal(meta)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="metadata"`)
	h.Set("Content-Type", "application/json")
	part, _ := w.CreatePart(h)
	_, _ = part.Write(m)
	h = textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="worker.js"; filename="worker.js"`)
	h.Set("Content-Type", "application/javascript+module")
	part, _ = w.CreatePart(h)
	_, _ = part.Write(relayWorker)
	_ = w.Close()
	return buf.Bytes(), w.FormDataContentType()
}

// relayRefusal is Cloudflare saying no.
type relayRefusal struct {
	text       string
	permission bool
}

func (r relayRefusal) Error() string { return r.text }

// call asks Cloudflare's API, and reads the result into out.
func (s RelaySetup) call(ctx context.Context, method, path string, in, out any, permission string) error {
	var body io.Reader
	kind := "application/json"
	switch v := in.(type) {
	case nil:
	case relayBody:
		body, kind = bytes.NewReader(v.b), v.kind
	default:
		b, _ := json.Marshal(v)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		return errors.New("Cloudflare cannot be reached; is this computer online?")
	}
	defer res.Body.Close()
	var answer struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&answer); err != nil && res.StatusCode/100 == 2 {
		return fmt.Errorf("Cloudflare answered strangely (%d)", res.StatusCode)
	}
	if !answer.Success || res.StatusCode/100 != 2 {
		why := fmt.Sprintf("status %d", res.StatusCode)
		if len(answer.Errors) > 0 {
			why = answer.Errors[0].Message
		}
		if permission == "any" && res.StatusCode/100 == 4 {
			return relayRefusal{"Cloudflare did not accept the token (" + why + "); copy it again, whole", true}
		}
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			text := "Cloudflare did not accept the token (" + why + ")"
			if permission != "any" {
				text = "the token may not do this (" + why + "). It needs the permission " + permission
			}
			return relayRefusal{text, true}
		}
		return relayRefusal{"Cloudflare said: " + why, false}
	}
	if out != nil && len(answer.Result) > 0 {
		return json.Unmarshal(answer.Result, out)
	}
	return nil
}

// relayAnswers tells whether a relay is up, and knows how much it was used.
func relayAnswers(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var state struct {
		Ready bool `json:"ready"`
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&state) == nil && state.Ready
}
