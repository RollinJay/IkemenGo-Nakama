package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/autostart"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// Supervisor is what the API uses of the supervisor (*supervisor.Supervisor).
type Supervisor interface {
	AddJob(j supervisor.Job)
	StartServer(ctx context.Context, id string) error
	StopServer(id string) error
	RestartServer(ctx context.Context, id string) error
	Status() []supervisor.ServerStatus
	MachineStatus() (map[supervisor.Component]supervisor.State, map[supervisor.Component]string)
	LogTail(id string, c supervisor.Component, n int) []string
	Subscribe() (<-chan supervisor.Event, func())
	Backup(ctx context.Context, id string) (string, error)
	ResetRanked(ctx context.Context, id, game string) error
	ReloadCaddy() error
	SetWakeLock(on bool)
	Redact(text string) string
}

// OS holds the calls that reach the operating system, so tests can replace them.
type OS struct {
	AutostartEnable  func(exe string, args []string) error
	AutostartDisable func() error
	AutostartStatus  func() (bool, string, error)
	EnableLinger     func() error
	LingerEnabled    func() (bool, error)
	Firewall         func(ctx context.Context, p firewall.Params) (firewall.Report, error)
	SmartAppControl  func() (firewall.SACState, error)
	QuickWAN         func(ctx context.Context, opt netcheck.WANOptions) (netcheck.WANReport, error)
	LANAddresses     func() ([]netcheck.LANAddress, error)
	DiskFree         func(path string) (uint64, error)
	IsAdmin          func() bool
	// CopySelf copies this program (and on Windows its -bg twin) into <root>/bin and returns
	// the copy autostart must run.
	CopySelf func(root string) (string, error)
}

// RealOS is the OS of this computer.
func RealOS() OS {
	return OS{
		AutostartEnable: autostart.Enable, AutostartDisable: autostart.Disable, AutostartStatus: autostart.Status,
		EnableLinger: autostart.EnableLinger, LingerEnabled: autostart.LingerEnabled,
		Firewall: firewall.Check, SmartAppControl: firewall.SmartAppControl,
		QuickWAN: netcheck.QuickWAN, LANAddresses: netcheck.LANAddresses,
		DiskFree: diskFree, IsAdmin: isAdmin, CopySelf: CopySelf,
	}
}

// Config builds a Server.
type Config struct {
	Store *store.Store
	// Sup is the supervisor. Live tells whether it runs (servers can be started); a CLI command
	// while no supervisor runs passes an idle one (backups and logs still work).
	Sup  Supervisor
	Live bool
	// Auth is the UI's credentials; nil for the in-process handler of the CLI.
	Auth    *Auth
	Version string
	// Background: this supervisor was not started by the user in the foreground (autostart,
	// run --background); on macOS it then refuses game-folder writes (spec §4.4).
	Background bool
	// Quit stops the supervisor (POST /api/quit); nil where there is none to stop.
	Quit func()
	// UI serves the static web UI (ui.Handler()).
	UI http.Handler
	// SafeClient returns the client for every request to a host a code, a list or a reply
	// names (a safehttp client). ForkClient is the plain client for GitHub releases.
	SafeClient func() *http.Client
	ForkClient *http.Client
	OS         OS
	// Logf receives the API's own log lines (no secrets).
	Logf func(format string, args ...any)
}

// Server is the JSON API of the web UI and the CLI (spec §2.4.6).
type Server struct {
	cfg    Config
	st     *store.Store
	events *broker

	opMu   sync.Mutex // serializes setup steps and other multi-file changes
	jobsMu sync.Mutex
	jobs   map[string]bool
	upnp   *upnpJob

	update updateState

	autoMu   sync.Mutex
	autoView AutostartView
	autoAt   time.Time
}

// New returns the API server.
func New(cfg Config) *Server {
	if cfg.SafeClient == nil {
		cfg.SafeClient = regional.HTTPClient
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.OS.DiskFree == nil {
		cfg.OS = RealOS()
	}
	s := &Server{cfg: cfg, st: cfg.Store, events: newBroker(), jobs: map[string]bool{}}
	s.upnp = newUPnPJob(s)
	return s
}

// Handler is the UI's handler: the checks of Auth in front of the API and the static UI.
func (s *Server) Handler() http.Handler {
	if s.cfg.Auth == nil {
		panic("api: Handler needs Config.Auth")
	}
	s.cfg.Auth.SetWarn(s.Logf)
	return s.cfg.Auth.Wrap(s.mux(true))
}

// LocalHandler is the API without the browser checks, for the CLI in this process.
func (s *Server) LocalHandler() http.Handler { return s.mux(false) }

// Error is an API error answer: {error, detail}.
type Error struct {
	Status int    `json:"-"`
	Code   string `json:"error"`
	Detail string `json:"detail,omitempty"`
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return e.Code
}

func errf(status int, code, format string, args ...any) error {
	return &Error{Status: status, Code: code, Detail: fmt.Sprintf(format, args...)}
}

func badRequest(format string, args ...any) error {
	return errf(http.StatusBadRequest, "bad_request", format, args...)
}

var errNotLive = &Error{Status: http.StatusConflict, Code: "not_running",
	Detail: "the supervisor is not running; start it with: ikemen-host run"}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, e *Error) {
	if e.Status == 0 {
		e.Status = http.StatusBadRequest
	}
	writeJSON(w, e.Status, e)
}

// handler is an API endpoint: it returns the answer to encode, or an error.
type handler func(r *http.Request) (any, error)

func (s *Server) h(f handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := f(r)
		if err != nil {
			s.writeErr(w, err)
			return
		}
		if raw, ok := v.(rawAnswer); ok {
			raw.write(w)
			return
		}
		if v == nil {
			v = map[string]bool{"ok": true}
		}
		writeJSON(w, http.StatusOK, v)
	}
}

func (s *Server) writeErr(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Status: http.StatusBadRequest, Code: "failed", Detail: err.Error()}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			e.Status, e.Code = http.StatusNotFound, "not_found"
		case errors.Is(err, store.ErrWrongPassphrase):
			e.Code = "wrong_passphrase"
		case errors.Is(err, context.DeadlineExceeded):
			e.Status, e.Code = http.StatusGatewayTimeout, "timeout"
		}
	}
	e.Detail = s.redact(e.Detail)
	writeError(w, e)
}

func (s *Server) redact(text string) string {
	if s.cfg.Sup != nil {
		return s.cfg.Sup.Redact(text)
	}
	return text
}

// rawAnswer is a non-JSON answer (a key file download).
type rawAnswer struct {
	contentType, filename string
	body                  []byte
}

func (a rawAnswer) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("Cache-Control", "no-store")
	if a.filename != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+a.filename+`"`)
	}
	w.WriteHeader(http.StatusOK)
	w.Write(a.body)
}

const maxBody = 1 << 20

// decode reads a JSON body into v (an empty body leaves v as it is).
func decode(r *http.Request, v any) error {
	if r.Body == nil { // a body-less call through the in-process client
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return badRequest("reading the request: %v", err)
	}
	if len(b) > maxBody {
		return errf(http.StatusRequestEntityTooLarge, "too_large", "the request is larger than %d bytes", maxBody)
	}
	if len(b) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, v); err != nil {
		return badRequest("the request is not valid JSON: %v", err)
	}
	return nil
}

// ctxFor bounds an operation that may take a while (downloads, server starts).
func ctxFor(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}

func (s *Server) mux(withUI bool) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/state", s.h(s.getState))
	m.HandleFunc("POST /api/quit", s.h(s.postQuit))
	m.HandleFunc("GET /api/events", s.serveEvents)
	m.HandleFunc("POST /api/wizard/{step}", s.h(s.postWizard))
	m.HandleFunc("GET /api/wizard", s.h(s.getWizard))
	m.HandleFunc("DELETE /api/wizard", s.h(s.deleteWizard))
	m.HandleFunc("GET /api/fs/list", s.h(s.fsList))

	m.HandleFunc("GET /api/programs", s.h(s.programsList))
	m.HandleFunc("POST /api/programs/install", s.h(s.programsInstall))
	m.HandleFunc("POST /api/programs/use", s.h(s.programsUse))

	m.HandleFunc("POST /api/servers/{id}/{action}", s.h(s.serverAction))
	m.HandleFunc("GET /api/servers/{id}/logs", s.h(s.serverLogs))

	m.HandleFunc("GET /api/ranking/describe", s.h(s.rankingDescribe))
	m.HandleFunc("POST /api/ranking/check", s.h(s.rankingCheck))
	m.HandleFunc("POST /api/ranking/save", s.h(s.rankingSave))
	m.HandleFunc("POST /api/ranking/preview", s.h(s.rankingPreview))
	m.HandleFunc("POST /api/ranked-reset", s.h(s.rankedReset))

	m.HandleFunc("GET /api/ports", s.h(s.getPorts))
	m.HandleFunc("POST /api/ports/upnp", s.h(s.postUPnP))
	m.HandleFunc("POST /api/autostart", s.h(s.postAutostart))
	m.HandleFunc("POST /api/settings/apply-pending", s.h(s.applyPending))
	m.HandleFunc("POST /api/settings/host", s.h(s.postHostSettings))
	m.HandleFunc("POST /api/settings", s.h(s.postHostSettings))
	m.HandleFunc("POST /api/update-check", s.h(s.postUpdateCheck))
	m.HandleFunc("GET /api/servers/{id}/settings", s.h(s.getServerSettings))

	m.HandleFunc("POST /api/invites", s.h(s.postInvite))
	m.HandleFunc("GET /api/invites", s.h(s.getInvites))
	m.HandleFunc("DELETE /api/invites/{id}", s.h(s.deleteInvite))
	m.HandleFunc("POST /api/approve/check", s.h(s.approveCheck))
	m.HandleFunc("POST /api/approve/accept", s.h(s.approveAccept))
	m.HandleFunc("POST /api/hostcodes", s.h(s.postHostCode))
	m.HandleFunc("GET /api/hostcodes", s.h(s.getHostCodes))
	m.HandleFunc("DELETE /api/hostcodes/{id}", s.h(s.deleteHostCode))
	m.HandleFunc("GET /api/requests", s.h(s.getRequests))
	m.HandleFunc("POST /api/requests/{id}/{action}", s.h(s.requestAction))
	m.HandleFunc("GET /api/hosts", s.h(s.getHosts))
	m.HandleFunc("POST /api/hosts/{id}/{action}", s.h(s.hostAction))
	m.HandleFunc("POST /api/publish", s.h(s.postPublish))

	m.HandleFunc("POST /api/join/parse", s.h(s.joinParse))
	m.HandleFunc("POST /api/join/setup", s.h(s.joinSetup))
	m.HandleFunc("GET /api/join/reply", s.h(s.joinReply))
	m.HandleFunc("POST /api/join/consent", s.h(s.joinConsent))
	m.HandleFunc("POST /api/join/send", s.h(s.joinSend))
	m.HandleFunc("GET /api/join/request", s.h(s.joinRequest))
	m.HandleFunc("GET /api/settings/pending", s.h(s.pendingReview))
	m.HandleFunc("POST /api/join/replace-creator", s.h(s.replaceCreator))

	m.HandleFunc("POST /api/game/{action}", s.h(s.gameAction))

	m.HandleFunc("GET /api/key", s.h(s.keyInfo))
	m.HandleFunc("POST /api/key/setup", s.h(s.keySetup))
	m.HandleFunc("POST /api/key/root", s.h(s.keyRoot))
	m.HandleFunc("POST /api/key/recovery", s.h(s.keyRecovery))
	m.HandleFunc("POST /api/key/delegate", s.h(s.keyDelegate))
	m.HandleFunc("POST /api/key/import", s.h(s.keyImport))
	m.HandleFunc("POST /api/key/recover", s.h(s.keyRecover))
	m.HandleFunc("POST /api/key/revoke-publishing", s.h(s.keyRevokePublishing))
	m.HandleFunc("POST /api/key/add-root", s.h(s.keyAddRoot))

	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, &Error{Status: http.StatusNotFound, Code: "not_found", Detail: r.Method + " " + r.URL.Path})
	})
	if withUI && s.cfg.UI != nil {
		m.Handle("/", s.cfg.UI)
	}
	return m
}

// postQuit stops the supervisor: its servers stop cleanly, then the program exits.
func (s *Server) postQuit(r *http.Request) (any, error) {
	if s.cfg.Quit == nil {
		return nil, errNotLive
	}
	s.logf("stopping at the user's request")
	go s.cfg.Quit()
	return nil, nil
}

// prober is the creator's remote checker, on the safe client.
func (s *Server) prober() probe.Prober { return probe.NewProber(s.cfg.SafeClient()) }

// Logf writes one line to ikemen-host's own log (Config.Logf) and to the event stream. The
// program points the host flows' Log functions here.
func (s *Server) Logf(format string, args ...any) {
	s.cfg.Logf(format, args...)
	s.events.publish(Event{Type: supervisor.EventLog, Component: HostLogComponent, Line: s.redact(fmt.Sprintf(format, args...))})
}

func (s *Server) logf(format string, args ...any) { s.Logf(format, args...) }

// serverConfig loads a server or answers 404.
func (s *Server) serverConfig(id string) (store.ServerConfig, error) {
	c, err := s.st.LoadServer(id)
	if errors.Is(err, fs.ErrNotExist) {
		return c, errf(http.StatusNotFound, "no_server", "there is no server %q", id)
	}
	return c, err
}

// creatorServer returns the creator's default server id (the list's), or the only creator
// server.
func (s *Server) creatorServer() (string, error) {
	if ls, err := creator.LoadListState(s.st); err == nil && ls.DefaultServer != "" {
		return ls.DefaultServer, nil
	}
	servers, err := s.st.Servers()
	if err != nil {
		return "", err
	}
	for _, c := range servers {
		if c.Role == store.RoleCreator || c.Role == store.RoleCreatorExternal {
			return c.ID, nil
		}
	}
	return "", errf(http.StatusConflict, "no_creator_server", "this computer has no creator server")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
