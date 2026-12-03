package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
)

// TestEndToEnd runs the join service on a test port (17381-17389, loopback) over a creator data
// folder with a host code: two volunteers fetch the invite with the code, set up from it and
// send their replies as requests; the creator checks and accepts one and declines the other,
// and each host's status poll says so.
func TestEndToEnd(t *testing.T) {
	w := newWorld(t)
	port := freeTestPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var nmu sync.Mutex
	var notified []string
	go func() {
		done <- Run(ctx, w.c.St, Options{Addr: "127.0.0.1:" + strconv.Itoa(port), Logf: w.logs.Logf,
			OnRequest: func(r creator.HostRequest) { nmu.Lock(); notified = append(notified, r.RequestID); nmu.Unlock() }})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	client := &http.Client{Timeout: 10 * time.Second}
	call := func(method, path, code string, in any) (int, map[string]string) {
		t.Helper()
		var b []byte
		if in != nil {
			b, _ = json.Marshal(in)
		}
		req, _ := http.NewRequest(method, base+path, bytes.NewReader(b))
		if code != "" {
			req.Header.Set(HeaderCode, code)
		}
		// What Caddy adds in front of the service.
		req.Header.Set("X-Forwarded-For", "203.0.113.77")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control %q", method, path, resp.Header.Get("Cache-Control"))
		}
		out := map[string]string{}
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	for i := 0; ; i++ {
		c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			c.Close()
			break
		}
		if i == 200 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// The host types the code as people do.
	typed := strings.ToLower(strings.ReplaceAll(w.rec.Code, "-", ""))
	st, out := call("GET", PathInvite, typed, nil)
	if st != http.StatusOK {
		t.Fatalf("invite: %d %v", st, out)
	}
	invite := out["invite"]

	// Volunteer 1: set up from the invite, request, checked and accepted.
	reply1 := w.join(t, "volunteer.ikemen.test", invite, "sa")
	st, out = call("POST", PathReq, w.rec.Code, map[string]string{"reply": reply1})
	if st != http.StatusAccepted || out["status"] != "pending" {
		t.Fatalf("request 1: %d %v", st, out)
	}
	id1 := out["request_id"]
	reqs, err := creator.ListRequests(w.c.St)
	if err != nil || len(reqs) != 1 || reqs[0].RequestID != id1 || reqs[0].Host != "volunteer.ikemen.test" {
		t.Fatalf("requests %+v %v", reqs, err)
	}
	rep, err := creator.CheckReply(ctx, w.c.St, reqs[0].Reply, w.prober)
	if err != nil || !rep.OK {
		t.Fatalf("check: %+v %v", rep.Lines, err)
	}
	if _, err := creator.AcceptReply(ctx, w.c.St, reqs[0].Reply, w.prober, false); err != nil {
		t.Fatal(err)
	}
	if st, out = call("GET", PathStatus+id1, "", nil); st != http.StatusOK || out["status"] != "approved" {
		t.Fatalf("status 1: %d %v", st, out)
	}

	// Volunteer 2: the same code, declined with a reason the host sees.
	st, out = call("GET", PathInvite, w.rec.Code, nil)
	if st != http.StatusOK || out["invite"] != invite {
		t.Fatalf("invite again (cached): %d", st)
	}
	reply2 := w.join(t, "volunteer2.ikemen.test", invite, "us-east")
	st, out = call("POST", PathReq, w.rec.Code, map[string]string{"reply": reply2})
	if st != http.StatusAccepted {
		t.Fatalf("request 2: %d %v", st, out)
	}
	id2 := out["request_id"]
	if id2 == id1 {
		t.Fatal("the same request id twice")
	}
	if err := creator.DeclineRequest(w.c.St, id2, "We have a US East server already."); err != nil {
		t.Fatal(err)
	}
	if st, out = call("GET", PathStatus+id2, "", nil); st != http.StatusOK || out["status"] != "declined" || out["reason"] != "We have a US East server already." {
		t.Fatalf("status 2: %d %v", st, out)
	}
	nmu.Lock()
	defer nmu.Unlock()
	if len(notified) != 2 {
		t.Fatalf("notified %v", notified)
	}
	codes, _ := creator.ListHostCodes(w.c.St)
	if codes[0].UsesLeft() != 9 {
		t.Fatalf("uses left %d", codes[0].UsesLeft())
	}
	logs := w.logs.String()
	if strings.Contains(strings.ToUpper(logs), strings.ToUpper(typed)) || strings.Contains(logs, w.rec.Code) {
		t.Fatalf("the log holds the code:\n%s", logs)
	}
}
