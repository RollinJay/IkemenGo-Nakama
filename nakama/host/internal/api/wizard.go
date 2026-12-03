package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
)

// Setup flows (wizard.json "flow").
const (
	FlowCreator  = "creator"  // §1.1: make a server for my game
	FlowExternal = "external" // §1.1a: I already run a server (list only)
	FlowJoin     = "join"     // §1.3: I have an invite code (or, with JoinModeHostCode, a host code)
)

// JoinModeHostCode is Answers.JoinMode for "Host for a game (I have a host code)": the join
// flow with the game folder and a host code instead of an invite code and a fingerprint.
const JoinModeHostCode = "host_code"

// FlowSteps are each flow's wizard steps, in order (POST /api/wizard/{step}).
var FlowSteps = map[string][]string{
	FlowCreator:  {"computer", "programs", "game", "identity", "ranking", "public", "ports", "start", "autostart", "keys", "profile", "zip"},
	FlowExternal: {"computer", "game", "identity", "existing", "keys", "export", "profile", "zip"},
	FlowJoin:     {"invite", "computer", "programs", "server", "public", "ports", "start", "autostart", "reply"},
}

// Check levels.
const (
	levelOK = iota
	levelWarn
	levelFail
)

// Check is one green, yellow or red line of a step.
type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`   // false: red, the step did not pass
	Warn   bool   `json:"warn"` // yellow: allowed, but read this
	Detail string `json:"detail,omitempty"`
}

// StepResult is a wizard step's answer: {ok, checks, data}.
type StepResult struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
	Data   any     `json:"data,omitempty"`
}

func (r *StepResult) add(id, label string, level int, detail string) {
	r.Checks = append(r.Checks, Check{ID: id, Label: label, OK: level != levelFail, Warn: level == levelWarn, Detail: detail})
}

func (r *StepResult) addErr(id, label string, err error) {
	r.add(id, label, levelFail, err.Error())
}

func (r *StepResult) finish() StepResult {
	r.OK = true
	for _, c := range r.Checks {
		if !c.OK {
			r.OK = false
		}
	}
	if r.Checks == nil {
		r.Checks = []Check{}
	}
	return *r
}

// WizardState is wizard.json: the flow, the answers so far (never a secret) and the steps that
// passed, so closing the browser loses nothing (spec §1.1).
type WizardState struct {
	V        int             `json:"v"`
	Flow     string          `json:"flow"`
	Answers  Answers         `json:"answers"`
	Done     map[string]bool `json:"done"`
	ServerID string          `json:"server_id,omitempty"` // the server the flow made
	Join     *JoinNote       `json:"join,omitempty"`      // what the invite step found
	// Step is the last step that passed when posted for real (not a check): the UI continues
	// after it, and the flow is finished once it is the flow's last step.
	Step      string    `json:"step,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`

	// check: this post only checks (POST /api/wizard/{step} with "check": true). A check
	// changes nothing: no download, no server, no key, no file and no wizard.json write.
	check bool
}

// JoinNote is what the invite step verified, for the later steps of the join flow.
type JoinNote struct {
	ListID        string `json:"list_id"`
	Game          string `json:"game"`
	Build         string `json:"build"`
	Title         string `json:"title"`
	CreatorName   string `json:"creator_name"`
	NakamaVersion string `json:"nakama_version"`
	RegionID      string `json:"region"`
	RegionLabel   string `json:"region_label"`
	RegionLocked  bool   `json:"region_locked"`
	Fingerprint   string `json:"fingerprint"`
	Official      bool   `json:"official"`
	// HostCode is set when the invite came with a host code: the code's id, the creator's
	// site and the regions the code allows (empty: any).
	HostCode *regional.HostCodeInfo `json:"host_code,omitempty"`
}

func (s *Server) loadWizard() (WizardState, error) {
	ws := WizardState{V: 1, Done: map[string]bool{}}
	b, err := os.ReadFile(s.st.Path("wizard.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return ws, nil
	}
	if err != nil {
		return ws, err
	}
	if err := json.Unmarshal(b, &ws); err != nil {
		return WizardState{V: 1, Done: map[string]bool{}}, nil // a broken file starts over
	}
	if ws.Done == nil {
		ws.Done = map[string]bool{}
	}
	return ws, nil
}

func (s *Server) saveWizard(ws WizardState) error {
	ws.V = 1
	ws.UpdatedAt = timeNow().UTC().Truncate(time.Second)
	b, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		return err
	}
	return privfile.Write(s.st.Path("wizard.json"), append(b, '\n'))
}

func (s *Server) getWizard(r *http.Request) (any, error) {
	ws, err := s.loadWizard()
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": ws, "steps": FlowSteps}, nil
}

// deleteWizard starts the wizard over (servers and keys already made stay).
func (s *Server) deleteWizard(r *http.Request) (any, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := os.Remove(s.st.Path("wizard.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return nil, nil
}

type stepFunc func(s *Server, ctx context.Context, ws *WizardState, sec Secrets) (StepResult, error)

var stepFuncs = map[string]stepFunc{
	"computer":  (*Server).stepComputer,
	"programs":  (*Server).stepPrograms,
	"game":      (*Server).stepGame,
	"identity":  (*Server).stepIdentity,
	"ranking":   (*Server).stepRanking,
	"public":    (*Server).stepPublic,
	"ports":     (*Server).stepPorts,
	"start":     (*Server).stepStart,
	"autostart": (*Server).stepAutostart,
	"keys":      (*Server).stepKeys,
	"profile":   (*Server).stepProfile,
	"zip":       (*Server).stepZip,
	"existing":  (*Server).stepExisting,
	"export":    (*Server).stepExport,
	"invite":    (*Server).stepInvite,
	"server":    (*Server).stepServer,
	"reply":     (*Server).stepReply,
}

// postWizard runs one wizard step: the body's fields (any subset of Answers, plus "flow",
// "check" and the Secrets fields) are merged into wizard.json's answers, the step's checks and
// action run, and the answer says which checks passed. With "check": true the step only
// checks: nothing is changed or saved (the UI's Check button and its first look at a step).
func (s *Server) postWizard(r *http.Request) (any, error) {
	step := r.PathValue("step")
	f, ok := stepFuncs[step]
	if !ok {
		return nil, errf(http.StatusNotFound, "no_step", "there is no wizard step %q", step)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return nil, badRequest("the request is too large or unreadable")
	}
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var head struct {
		Flow     string  `json:"flow"`
		Check    bool    `json:"check"`
		JoinMode *string `json:"join_mode"`
	}
	var sec Secrets
	if json.Unmarshal(raw, &head) != nil || json.Unmarshal(raw, &sec) != nil {
		return nil, badRequest("the request is not valid JSON")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ws, err := s.loadWizard()
	if err != nil {
		return nil, err
	}
	if head.Flow != "" && head.Flow != ws.Flow {
		if _, ok := FlowSteps[head.Flow]; !ok {
			return nil, badRequest("unknown flow %q (creator, external or join)", head.Flow)
		}
		ws = WizardState{V: 1, Flow: head.Flow, Done: map[string]bool{}}
	}
	if ws.Flow == "" {
		return nil, badRequest(`the first step needs "flow": creator, external or join`)
	}
	// Switching between "I have an invite code" and "Host for a game" starts that setup over.
	if ws.Flow == FlowJoin && head.JoinMode != nil && *head.JoinMode != ws.Answers.JoinMode {
		if *head.JoinMode != "" && *head.JoinMode != JoinModeHostCode {
			return nil, badRequest(`join_mode is "host_code" or ""`)
		}
		ws = WizardState{V: 1, Flow: FlowJoin, Done: map[string]bool{}}
	}
	if !slices.Contains(FlowSteps[ws.Flow], step) {
		return nil, badRequest("the %s flow has no step %q", ws.Flow, step)
	}
	if err := json.Unmarshal(raw, &ws.Answers); err != nil {
		return nil, badRequest("the answers do not fit: %v", err)
	}
	ctx, cancel := ctxFor(r, 30*time.Minute)
	defer cancel()
	ws.check = head.Check
	res, err := f(s, ctx, &ws, sec)
	if err != nil {
		return nil, err
	}
	res = res.finish()
	if head.Check {
		return res, nil
	}
	ws.Done[step] = res.OK
	if res.OK {
		ws.Step = step
	}
	if err := s.saveWizard(ws); err != nil {
		return nil, err
	}
	s.events.publish(Event{Type: EventStep, Step: step, Line: stepLine(res)})
	return res, nil
}

func stepLine(r StepResult) string {
	if r.OK {
		return "passed"
	}
	return "needs attention"
}
