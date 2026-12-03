package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/inbox"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// creatorEnv is the API over a test creator's data folder, with the test network for the
// approval checks.
type creatorEnv struct {
	*testEnv
	env *probetest.Env
	c   *creatortest.Creator
}

func newCreatorEnv(t *testing.T) *creatorEnv {
	t.Helper()
	env := probetest.New(t)
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	e := &testEnv{t: t, st: c.St, sup: &fakeSup{}, os: &fakeOS{}}
	e.srv = New(Config{Store: c.St, Sup: e.sup, Live: true, Version: "test", OS: e.os.os(c.St.Root), SafeClient: env.Client})
	e.h = e.srv.LocalHandler()
	return &creatorEnv{testEnv: e, env: env, c: c}
}

// send posts a reply through the join service's handler, as a host's app does.
func (ce *creatorEnv) send(t *testing.T, h http.Handler, code, reply, ip string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"reply": reply})
	r := httptest.NewRequest("POST", "http://creator.ikemen.test"+inbox.PathReq, bytes.NewReader(b))
	r.RemoteAddr = ip + ":1"
	r.Header.Set(inbox.HeaderCode, code)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]string
	json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusAccepted {
		t.Fatalf("request: %d %s", w.Code, w.Body)
	}
	return out["request_id"]
}

func TestHostCodesAPI(t *testing.T) {
	ce := newCreatorEnv(t)
	st := ce.c.St

	// The join service is one of the creator's jobs.
	ce.srv.EnsureJobs()
	if !slices.Contains(ce.sup.jobs, "inbox") {
		t.Fatalf("jobs %v", ce.sup.jobs)
	}

	for _, bad := range []map[string]any{{"uses": 101}, {"days": 61}, {"days": -1}, {"note": strings.Repeat("n", 201)},
		{"regions": []map[string]string{{"id": "Not A Region"}}}, {"regions": []map[string]string{{"id": "xx"}}}} {
		if code, m := ce.do("POST", "/api/hostcodes", bad); code != http.StatusBadRequest {
			t.Errorf("%v: %d %v", bad, code, m)
		}
	}
	code, m := ce.do("POST", "/api/hostcodes", map[string]any{"note": "for Toni", "uses": 3, "days": 10,
		"regions": []map[string]string{{"id": "sa"}, {"id": "us-east", "label": "US East Coast"}}})
	if code != 200 {
		t.Fatalf("POST /api/hostcodes: %d %v", code, m)
	}
	var ans HostCodeAnswer
	b, _ := json.Marshal(m)
	json.Unmarshal(b, &ans)
	if ans.Code == "" || ans.Record.Code != ans.Code || ans.Record.MaxUses != 3 || len(ans.Record.Regions) != 2 ||
		ans.Record.Regions[0].Label != "South America" || ans.Record.Regions[1].Label != "US East Coast" ||
		ans.Record.ExpiresAt.Sub(ans.Record.IssuedAt) != 10*24*time.Hour {
		t.Fatalf("answer %+v", ans)
	}
	if !strings.Contains(ans.Message, ans.Code) || !strings.Contains(ans.Message, "Demo Fighters Online") ||
		!strings.Contains(ans.Message, "'Host for a game'") || strings.Contains(strings.ToLower(ans.Message), "fingerprint") {
		t.Fatalf("message %q", ans.Message)
	}
	code, m = ce.do("GET", "/api/hostcodes", nil)
	if code != 200 || len(m["list"].([]any)) != 1 || m["list"].([]any)[0].(map[string]any)["status"] != "open" {
		t.Fatalf("GET /api/hostcodes: %d %v", code, m)
	}

	// A host's request arrives through the join service: an event, a badge.
	events, stop := ce.srv.events.subscribe()
	defer stop()
	h := inbox.NewHandler(st, ce.srv.inboxJob().O)
	r := httptest.NewRequest("GET", "http://creator.ikemen.test"+inbox.PathInvite, nil)
	r.RemoteAddr = "198.51.100.1:1"
	r.Header.Set(inbox.HeaderCode, ans.Code)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var got map[string]string
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 {
		t.Fatalf("invite: %d %s", w.Code, w.Body)
	}
	v := creatortest.NewVolunteer(t, ce.env, "volunteer.ikemen.test")
	cfg, err := regional.SetupFromInvite(context.Background(), v.St, got["invite"], ce.c.Fingerprint(t), regional.JoinAnswers{
		Region: "sa", RegionLabel: "South America", Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port,
		PublishConsent: true})
	if err != nil {
		t.Fatal(err)
	}
	v.Serve(t, cfg.ID)
	reply, err := regional.Reply(v.St, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := ce.send(t, h, ans.Code, reply, "198.51.100.1")
	select {
	case ev := <-events:
		for ev.Type != EventRequests {
			ev = <-events
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no requests event")
	}
	code, m = ce.do("GET", "/api/requests", nil)
	if code != 200 || m["pending"] != 1.0 || m["inbox_port"] != 17381.0 ||
		!strings.Contains(m["caddy_snippet"].(string), "reverse_proxy 127.0.0.1:17381") {
		t.Fatalf("GET /api/requests: %d %v", code, m)
	}
	req := m["requests"].([]any)[0].(map[string]any)
	if req["request_id"] != id || req["server_id"] != cfg.ID || req["operator"] != "Volunteer" || req["status"] != "pending" {
		t.Fatalf("request %v", req)
	}
	if _, ok := req["ip_hash"]; ok {
		t.Fatal("the address hash is shown")
	}
	code, m = ce.do("GET", "/api/state", nil)
	if cr := m["creator"].(map[string]any); code != 200 || cr["host_requests_pending"] != 1.0 || cr["open_host_codes"] != 1.0 {
		t.Fatalf("state creator: %v", m["creator"])
	}

	// Check, accept.
	code, m = ce.do("POST", "/api/requests/"+id+"/check", nil)
	if code != 200 || m["ok"] != true || m["host_code"] == nil {
		t.Fatalf("check: %d %v", code, m)
	}
	if strings.Contains(mustJSON(m), ans.Code) {
		t.Fatal("the report holds the host code")
	}
	digest, _ := m["reply_digest"].(string)
	if digest != creator.ReplyDigest(reply) {
		t.Fatalf("reply_digest %q", digest)
	}
	// A reply the creator did not check (the host sent a new one meanwhile) is not added.
	if code, m = ce.do("POST", "/api/requests/"+id+"/accept", map[string]any{"reply_digest": strings.Repeat("0", 64)}); code != http.StatusConflict ||
		m["error"] != "request_changed" {
		t.Fatalf("accept a changed request: %d %v", code, m)
	}
	code, m = ce.do("POST", "/api/requests/"+id+"/accept", map[string]any{"allow_names": false, "reply_digest": digest})
	if code != 200 || m["ok"] != true {
		t.Fatalf("accept: %d %v", code, m)
	}
	if s, _, _ := creator.RequestStatus(st, id); s != creator.RequestApproved {
		t.Fatalf("status %q", s)
	}
	// A decided request no longer keeps the reply itself.
	if r, err := creator.GetRequest(st, id); err != nil || r.Reply != "" || r.ServerID != cfg.ID {
		t.Fatalf("decided request %+v %v", r, err)
	}
	if code, m = ce.do("POST", "/api/requests/"+id+"/accept", nil); code != http.StatusConflict {
		t.Fatalf("accept twice: %d %v", code, m)
	}

	// Decline another host's request with a reason.
	id2 := ce.send(t, h, ans.Code, craftOther(t, reply, "demo-sa2", "other.ikemen.test"), "198.51.100.2")
	if code, _ := ce.do("POST", "/api/requests/"+id2+"/decline", map[string]any{"reason": strings.Repeat("r", 201)}); code != http.StatusBadRequest {
		t.Fatalf("long reason: %d", code)
	}
	if code, m := ce.do("POST", "/api/requests/"+id2+"/decline", map[string]any{"reason": "  We are full.  "}); code != 200 {
		t.Fatalf("decline: %d %v", code, m)
	}
	if s, why, _ := creator.RequestStatus(st, id2); s != creator.RequestDeclined || why != "We are full." {
		t.Fatalf("declined: %q %q", s, why)
	}
	for _, p := range []string{"/api/requests/" + strings.Repeat("0", 32) + "/check", "/api/requests/nope/decline", "/api/requests/" + id2 + "/frobnicate"} {
		if code, _ := ce.do("POST", p, nil); code != http.StatusNotFound {
			t.Errorf("%s: %d", p, code)
		}
	}

	// Cancel.
	if code, _ := ce.do("DELETE", "/api/hostcodes/"+ans.Record.ID, nil); code != 200 {
		t.Fatalf("cancel: %d", code)
	}
	if code, _ := ce.do("DELETE", "/api/hostcodes/hc_nope", nil); code != http.StatusNotFound {
		t.Fatalf("cancel unknown: %d", code)
	}
	code, m = ce.do("GET", "/api/hostcodes", nil)
	if l := m["list"].([]any); code != 200 || l[0].(map[string]any)["status"] != "cancelled" || len(l[0].(map[string]any)["used_by"].([]any)) != 1 {
		t.Fatalf("after cancel: %v", m)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// craftOther re-signs reply as another host (a fresh key) with another server id and host.
func craftOther(t *testing.T, reply, id, host string) string {
	t.Helper()
	e, err := hostproto.DecodeCode(reply)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := e.PayloadBytes()
	var r hostproto.Reply
	json.Unmarshal(p, &r)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	r.HostKey = hostproto.FormatPublicKey(priv.Public().(ed25519.PublicKey))
	r.Server.ID, r.Server.Host = id, host
	b, _ := json.Marshal(r)
	env, err := hostproto.Sign(hostproto.KindReply, b, priv)
	if err != nil {
		t.Fatal(err)
	}
	c, err := hostproto.EncodeCode(env)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
