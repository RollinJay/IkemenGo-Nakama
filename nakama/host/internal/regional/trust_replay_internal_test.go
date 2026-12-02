package regional

// Replays nakama/hostproto/testdata/trust.json (the shared §3.1 scenario table) through the
// mirror job's fetch path, so the volunteer's app and the engine cannot drift apart.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

type trustFile struct {
	Scenarios []struct {
		Name    string `json:"name"`
		Anchors struct {
			Roots    []string `json:"roots"`
			Recovery []string `json:"recovery"`
			ListID   string   `json:"list_id"`
			MinSeq   int64    `json:"min_seq"`
		} `json:"anchors"`
		State hostproto.TrustState `json:"state"`
		Steps []struct {
			Note     string               `json:"note"`
			Now      time.Time            `json:"now"`
			Envelope json.RawMessage      `json:"envelope"`
			Accept   bool                 `json:"accept"`
			State    hostproto.TrustState `json:"state"`
		} `json:"steps"`
	} `json:"scenarios"`
}

func normState(s hostproto.TrustState) hostproto.TrustState {
	if s.LearnedRoots == nil {
		s.LearnedRoots = []string{}
	}
	if s.Revoked == nil {
		s.Revoked = []string{}
	}
	return s
}

func TestTrustScenariosThroughMirror(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "hostproto", "testdata", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tf trustFile
	if err := json.Unmarshal(b, &tf); err != nil {
		t.Fatal(err)
	}
	env := probetest.New(t)
	var serving atomic.Value
	_, port := env.Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/ikemen/servers.json" {
			http.NotFound(w, r)
			return
		}
		w.Write(serving.Load().([]byte))
	}))
	oldHTTP, oldNow := HTTPClient, timeNow
	HTTPClient = env.Client
	t.Cleanup(func() { HTTPClient, timeNow = oldHTTP, oldNow })
	t.Setenv("IKEMEN_HOST_TEST", "1")

	ran := 0
	for _, sc := range tf.Scenarios {
		if sc.Anchors.MinSeq != 0 {
			continue // a game directory's min_seq; invites (and so regional servers) have none
		}
		t.Run(sc.Name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "data"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			id := "demo-sa"
			cfg := store.ServerConfig{ID: id, Role: store.RoleRegional, Region: "sa", RegionLabel: "South America",
				PublicHost: "volunteer.ikemen.test", PublicPort: 443, ServerKey: "0123456789abcdef01234567",
				ModulesSource: "bundle:" + "00", AutoApplySettings: true,
				Creator: &store.CreatorLink{ListID: sc.Anchors.ListID, CreatorKeys: sc.Anchors.Roots, RecoveryKeys: sc.Anchors.Recovery,
					ListURLs: []string{publicinfo.WellKnownURL("creator.ikemen.test", port, "servers.json")}}}
			if err := st.SaveServer(cfg); err != nil {
				t.Fatal(err)
			}
			// Settings to follow from: those of the first list.
			var first hostproto.Envelope
			json.Unmarshal(sc.Steps[0].Envelope, &first)
			p, _ := first.PayloadBytes()
			var l hostproto.ServerList
			json.Unmarshal(p, &l)
			if err := st.SaveSettings(id, l.Settings); err != nil {
				t.Fatal(err)
			}
			if err := saveTrust(st, id, sc.State); err != nil {
				t.Fatal(err)
			}
			for i, step := range sc.Steps {
				serving.Store([]byte(step.Envelope))
				timeNow = func() time.Time { return step.Now }
				_, err := MirrorOnce(context.Background(), st, id, nil)
				if accepted := err == nil; accepted != step.Accept {
					t.Fatalf("step %d (%s): accepted %v, want %v (%v)", i, step.Note, accepted, step.Accept, err)
				}
				got, _ := LoadTrust(st, id)
				if !reflect.DeepEqual(normState(got), normState(step.State)) {
					t.Fatalf("step %d (%s): state %+v, want %+v", i, step.Note, got, step.State)
				}
			}
		})
		ran++
	}
	if ran < 15 {
		t.Fatalf("only %d scenarios ran", ran)
	}
}
