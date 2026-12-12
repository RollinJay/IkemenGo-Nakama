package room

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeCloudflare is Cloudflare's API, as far as RelaySetup uses it.
type fakeCloudflare struct {
	t         *testing.T
	mu        sync.Mutex
	subdomain string
	tag       string            // the Worker's migrations
	may       map[string]bool   // what the token may do: "realtime", "workers"
	meta      map[string]any    // the last upload's
	module    string            // and its code
	asked     []string          // method and path
	secrets   map[string]string // and plain values
	keys      []string          // the TURN keys' IDs, all named nakama-room-relay but "other"
	made      int
}

func (c *fakeCloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, r.Method+" "+r.URL.Path)
	answer := func(status int, result any, why string) {
		w.WriteHeader(status)
		errs := []map[string]any{}
		if why != "" {
			errs = append(errs, map[string]any{"code": 10000, "message": why})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": status/100 == 2, "errors": errs, "result": result})
	}
	if r.Header.Get("Authorization") != "Bearer cfut_token" {
		answer(401, nil, "Invalid API Token")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/accounts/acc1")
	need := ""
	if strings.HasPrefix(path, "/calls/turn_keys") {
		need = "realtime"
	}
	if strings.HasPrefix(path, "/workers/") {
		need = "workers"
	}
	if need != "" && !c.may[need] {
		answer(403, nil, "Authentication error")
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/accounts":
		answer(200, []map[string]string{{"id": "acc1", "name": "Somebody's Account"}}, "")
	case r.Method == "POST" && path == "/calls/turn_keys":
		c.made++
		uid := fmt.Sprintf("key-%d", c.made)
		c.keys = append(c.keys, uid)
		answer(201, map[string]string{"uid": uid, "secret": "key-secret", "name": "nakama-room-relay"}, "")
	case r.Method == "GET" && path == "/calls/turn_keys":
		list := []map[string]string{}
		for _, k := range c.keys {
			name := "nakama-room-relay"
			if k == "other" {
				name = "nakama-room-turn"
			}
			list = append(list, map[string]string{"uid": k, "name": name})
		}
		answer(200, list, "")
	case r.Method == "DELETE" && strings.HasPrefix(path, "/calls/turn_keys/"):
		uid := strings.TrimPrefix(path, "/calls/turn_keys/")
		if uid == "other" {
			c.t.Error("removed another relay's key")
		}
		for i, k := range c.keys {
			if k == uid {
				c.keys = append(c.keys[:i], c.keys[i+1:]...)
				answer(200, nil, "")
				return
			}
		}
		answer(404, nil, "no such key")
	case r.Method == "GET" && path == "/workers/subdomain":
		if c.subdomain == "" {
			answer(404, nil, "This account does not have a workers.dev subdomain")
			return
		}
		answer(200, map[string]string{"subdomain": c.subdomain}, "")
	case r.Method == "PUT" && path == "/workers/subdomain":
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		c.subdomain = b["subdomain"]
		answer(200, b, "")
	case r.Method == "PUT" && path == "/workers/scripts/nakama-room-relay":
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		form := multipart.NewReader(r.Body, params["boundary"])
		c.meta, c.module = nil, ""
		for {
			p, err := form.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			switch p.FormName() {
			case "metadata":
				_ = json.Unmarshal(b, &c.meta)
			case "worker.js":
				if p.Header.Get("Content-Type") == "application/javascript+module" {
					c.module = string(b)
				}
			}
		}
		m, _ := c.meta["migrations"].(map[string]any)
		switch {
		case c.tag == "" && m["new_tag"] == "v1" && m["old_tag"] == nil:
		case c.tag == "v1" && m["old_tag"] == "v1":
		default:
			answer(400, nil, "migration tags do not match")
			return
		}
		c.tag = "v1"
		c.secrets = map[string]string{}
		for _, b := range c.meta["bindings"].([]any) {
			b := b.(map[string]any)
			if t, _ := b["type"].(string); t == "secret_text" || t == "plain_text" {
				c.secrets[b["name"].(string)] = b["text"].(string)
			}
		}
		answer(200, map[string]string{"id": "nakama-room-relay"}, "")
	case r.Method == "PUT" && path == "/workers/scripts/nakama-room-relay/schedules":
		answer(200, nil, "")
	case r.Method == "POST" && path == "/workers/scripts/nakama-room-relay/subdomain":
		var b map[string]bool
		_ = json.NewDecoder(r.Body).Decode(&b)
		if !b["enabled"] || b["previews_enabled"] {
			c.t.Errorf("subdomain %v", b)
		}
		answer(200, b, "")
	default:
		c.t.Errorf("asked %s %s", r.Method, r.URL.Path)
		answer(404, nil, "no route")
	}
}

func TestRelaySetup(t *testing.T) {
	c := &fakeCloudflare{t: t, may: map[string]bool{"realtime": true, "workers": true}}
	api := httptest.NewServer(c)
	defer api.Close()
	var reached []string
	setup := RelaySetup{Token: "cfut_token\n", api: api.URL, reach: func(_ context.Context, url string) bool {
		reached = append(reached, url)
		return true
	}}
	url, ready, err := setup.Run(context.Background())
	if err != nil || !ready {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "https://nakama-room-relay.rooms-") || !strings.HasSuffix(url, ".workers.dev/") || len(reached) != 1 || reached[0] != url {
		t.Errorf("%s %v", url, reached)
	}
	want := map[string]string{"ACCOUNT_ID": "acc1", "TURN_KEY_ID": "key-1", "TURN_KEY_TOKEN": "key-secret", "ANALYTICS_TOKEN": "cfut_token", "LIMIT_GB": "800", "HOURLY": "60"}
	for k, v := range want {
		if c.secrets[k] != v {
			t.Errorf("%s: %q", k, c.secrets[k])
		}
	}
	if c.meta["main_module"] != "worker.js" || c.meta["compatibility_date"] == "" || c.meta["logpush"] != false ||
		c.meta["observability"].(map[string]any)["enabled"] != false || !strings.Contains(c.module, "export class Gate") {
		t.Errorf("%v", c.meta)
	}

	// Again: the same address, and the storage that is there. Asked, the
	// player keeps the old key; then removes the two old ones, and not
	// another relay's.
	c.keys = append(c.keys, "other")
	asked := []int{}
	setup.OldKeys = func(n int) bool { asked = append(asked, n); return len(asked) == 2 }
	again, _, err := setup.Run(context.Background())
	if err != nil || again != url || c.secrets["TURN_KEY_ID"] != "key-2" {
		t.Errorf("%s %v %s", again, err, c.secrets["TURN_KEY_ID"])
	}
	if _, _, err := setup.Run(context.Background()); err != nil {
		t.Error(err)
	}
	if fmt.Sprint(asked) != "[1 2]" || fmt.Sprint(c.keys) != "[other key-3]" {
		t.Errorf("asked %v, keys %v", asked, c.keys)
	}
	// Nothing to ask about.
	c.keys = nil
	if _, _, err := setup.Run(context.Background()); err != nil || len(asked) != 2 || fmt.Sprint(c.keys) != "[key-4]" {
		t.Errorf("%v %v %v", err, asked, c.keys)
	}
	setup.OldKeys = nil

	// A token without a permission says which.
	c.may["realtime"] = false
	if _, _, err := setup.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Cloudflare Realtime") {
		t.Error(err)
	}
	c.may["realtime"], c.may["workers"] = true, false
	if _, _, err := setup.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Workers Scripts") {
		t.Error(err)
	}
	// The key that it made for nothing is gone again.
	if fmt.Sprint(c.keys) != "[key-4]" || c.made != 5 {
		t.Errorf("keys %v", c.keys)
	}
	setup.Token = "cfut_other"
	if _, _, err := setup.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "did not accept the token") {
		t.Error(err)
	}
	for _, bad := range []string{"", "two words", "-x"} {
		setup.Token, setup.Name = "cfut_token", ""
		if bad == "-x" {
			setup.Name = bad
		} else {
			setup.Token = bad
		}
		if _, _, err := setup.Run(context.Background()); err == nil {
			t.Error(bad)
		}
	}
}
