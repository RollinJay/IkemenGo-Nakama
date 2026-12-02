package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// Event is one server-sent event of GET /api/events. The supervisor's events (status, log,
// job) keep their fields; the API adds "progress" (a download: Program, Done, Total) and
// "step" (a setup step's message: Step, Line).
type Event struct {
	Type      string                   `json:"type"`
	Time      time.Time                `json:"time"`
	Server    string                   `json:"server,omitempty"`
	Component supervisor.Component     `json:"component,omitempty"`
	Line      string                   `json:"line,omitempty"`
	Status    *supervisor.ServerStatus `json:"status,omitempty"`
	Job       string                   `json:"job,omitempty"`
	Error     string                   `json:"error,omitempty"`
	Program   string                   `json:"program,omitempty"`
	Done      int64                    `json:"done,omitempty"`
	Total     int64                    `json:"total,omitempty"`
	Step      string                   `json:"step,omitempty"`
}

// Event types the API adds to the supervisor's.
const (
	EventProgress = "progress"
	EventStep     = "step"
)

// broker fans the API's own events out to the event streams.
type broker struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func newBroker() *broker { return &broker{subs: map[chan Event]struct{}{}} }

func (b *broker) subscribe() (chan Event, func()) {
	ch := make(chan Event, 256)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

// publish never blocks: a slow reader misses events rather than stalling the API.
func (b *broker) publish(ev Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func fromSupervisor(e supervisor.Event) Event {
	return Event{Type: e.Type, Time: e.Time, Server: e.Server, Component: e.Component, Line: e.Line,
		Status: e.Status, Job: e.Job, Error: e.Error}
}

// serveEvents is GET /api/events: the supervisor's status, log and job events plus the API's
// progress events, as server-sent events, with a comment every 20 s to keep it open.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, &Error{Status: http.StatusInternalServerError, Code: "no_stream"})
		return
	}
	var supCh <-chan supervisor.Event
	if s.cfg.Sup != nil && s.cfg.Live {
		ch, stop := s.cfg.Sup.Subscribe()
		defer stop()
		supCh = ch
	}
	apiCh, stop := s.events.subscribe()
	defer stop()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": ikemen-host events\n\n")
	fl.Flush()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	send := func(ev Event) bool {
		b, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-supCh:
			if !ok {
				supCh = nil
				continue
			}
			if !send(fromSupervisor(e)) {
				return
			}
		case e := <-apiCh:
			if !send(e) {
				return
			}
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}
