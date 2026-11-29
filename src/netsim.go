package main

import (
	"bytes"
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The network simulator: a testing aid in the spirit of Clumsy or Linux's
// netem, built into the engine so that it works on every platform and needs
// no administrator rights. It is off unless -netsim, the IKEMEN_NETSIM
// environment variable or [Debug] NetSim gives it a profile, and when it is
// off every hook is one nil check.
//
// A profile impairs each direction of each kind of traffic on its own:
//
//	udp    every UDP datagram the game exchanges with the other player: the
//	       P2P paths (direct IPv4, IPv6, the UDP relay) with their handshake,
//	       the GGPO and KCP traffic the P2P mux carries, and legacy -ip
//	       rollback's GGPO socket
//	ws     the Nakama realtime websocket (matchmaking, lobby, chat, signals,
//	       the websocket relay and the server-relayed watch stream)
//	watch  the watch stream only: a watch link's own P2P session, and the
//	       stream's messages on the websocket (replay header, chunk, end and
//	       reset op codes). A direction no watch section names takes the
//	       profile of the path that carries it (udp or ws); a direction one
//	       names takes the watch profile, and "watch:off" leaves the stream
//	       unshaped. On the websocket the watch profile only sets each watch
//	       message's delay: the stream stays one TCP stream, in order.
//	tcp    legacy -ip netplay's TCP session stream
//
// UDP gets datagram behaviour (loss, duplicates and, with jitter, reordering);
// ws and tcp are streams, as the real ones are TCP: nothing is lost,
// duplicated or reordered, a loss costs a retransmission delay that holds
// back everything behind it, and an outage stalls the stream until it ends.
//
// Not simulated: Nakama's HTTP calls (authentication, RPCs), STUN requests,
// the UDP relay's own join and keepalive messages, and websocket ping/pong
// control frames.

// netsimKind is a kind of link the simulator shapes.
type netsimKind int

const (
	netsimUDP netsimKind = iota
	netsimWS
	netsimTCP
	netsimWatchUDP // a watch link's P2P session
	netsimKinds
)

// The watch stream's messages on the websocket have no pair of their own:
// the ws links shape them with a second shaper (netsimLink.alt), so that
// the websocket stays one ordered stream.

func (k netsimKind) String() string {
	return [...]string{"udp", "ws", "tcp", "watch/udp"}[k]
}

// stream reports whether the kind is carried by TCP.
func (k netsimKind) stream() bool { return k == netsimWS || k == netsimTCP }

// section is the spec selector whose sections apply to the kind.
func (k netsimKind) section() string {
	switch k {
	case netsimWS:
		return "ws"
	case netsimTCP:
		return "tcp"
	case netsimWatchUDP:
		return "watch"
	}
	return "udp"
}

const (
	netsimDirIn  = 0 // what this game receives
	netsimDirOut = 1 // what this game sends
)

// netsimProfile is the impairment of one direction of one kind of link.
type netsimProfile struct {
	Latency   time.Duration // one way, added to every packet
	Jitter    time.Duration // each packet's delay is Latency ± up to Jitter
	NoReorder bool          // jitter never reorders datagrams
	Loss      float64       // fraction of packets lost
	Burst     float64       // mean length of a loss burst in packets (Gilbert-Elliott); <= 1: independent losses
	Dup       float64       // fraction of datagrams delivered twice
	Bandwidth float64       // bytes per second, 0 for no cap
	Queue     time.Duration // how long a datagram may wait for bandwidth before it is dropped
	OutageFor time.Duration // the link drops everything for OutageFor ...
	OutageGap time.Duration // ... at the end of every OutageGap
}

const netsimDefaultQueue = 500 * time.Millisecond

func (p netsimProfile) active() bool {
	return p.Latency > 0 || p.Jitter > 0 || p.Loss > 0 || p.Dup > 0 || p.Bandwidth > 0 ||
		(p.OutageFor > 0 && p.OutageGap > 0)
}

func (p netsimProfile) String() string {
	if !p.active() {
		return "none"
	}
	var parts []string
	if p.Latency > 0 || p.Jitter > 0 {
		s := "lat " + p.Latency.String()
		if p.Jitter > 0 {
			s += " ±" + p.Jitter.String()
			if p.NoReorder {
				s += " (in order)"
			}
		}
		parts = append(parts, s)
	}
	if p.Loss > 0 {
		s := "loss " + strconv.FormatFloat(p.Loss*100, 'g', 4, 64) + "%"
		if p.Burst > 1 {
			s += " in bursts of ~" + strconv.FormatFloat(p.Burst, 'g', 4, 64)
		}
		parts = append(parts, s)
	}
	if p.Dup > 0 {
		parts = append(parts, "dup "+strconv.FormatFloat(p.Dup*100, 'g', 4, 64)+"%")
	}
	if p.Bandwidth > 0 {
		parts = append(parts, fmt.Sprintf("bw %.0f kbit/s (queue %v)", p.Bandwidth*8/1000, p.Queue))
	}
	if p.OutageFor > 0 && p.OutageGap > 0 {
		parts = append(parts, fmt.Sprintf("outage %v every %v", p.OutageFor, p.OutageGap))
	}
	return strings.Join(parts, ", ")
}

// netsimPresets are named profiles, one way (each applies to both
// directions, so a round trip pays the latency twice).
var netsimPresets = map[string]string{
	"lan":           "lat=1,jitter=1",
	"wifi":          "lat=6,jitter=12,loss=1,burst=2",
	"4g":            "lat=30,jitter=15,loss=0.5,burst=2",
	"lte":           "lat=30,jitter=15,loss=0.5,burst=2",
	"3g":            "lat=100,jitter=40,loss=2,bw=384k",
	"transatlantic": "lat=45,jitter=5,loss=0.2",
	"transpacific":  "lat=75,jitter=8,loss=0.5",
	"congested":     "lat=25,jitter=35,loss=2,burst=3,bw=1m,queue=200",
	"bad":           "lat=70,jitter=40,loss=5,burst=3,dup=1,outage=300/15000",
	"outage":        "outage=1000/10000",
}

// netsimAssign is one key=value of a spec.
type netsimAssign struct{ key, val string }

// netsimSpec is a parsed -netsim value: the assignments of each selector
// ("" for all kinds, or udp, ws, watch, tcp; each with an optional .in or
// .out), in the order given.
type netsimSpec struct {
	seed     uint64
	seedSet  bool
	sections map[string][]netsimAssign
}

var netsimSections = map[string]bool{"": true, "udp": true, "ws": true, "watch": true, "tcp": true}

// parseNetsimSpec parses the -netsim syntax:
//
//	spec     = section { ";" section }
//	section  = [ selector ":" ] item { "," item }
//	selector = path [ "." dir ] | dir      path: all udp ws watch tcp
//	                                       dir:  in (down) or out (up)
//	item     = key "=" value | preset | "off"
//
// For example "lat=80,jitter=20,loss=2;watch:jitter=60;udp.out:bw=256k".
// A preset starts from nothing: it clears what came before it for the
// paths and directions its section covers, as "off" does.
func parseNetsimSpec(text string) (*netsimSpec, error) {
	spec := &netsimSpec{sections: map[string][]netsimAssign{}}
	text = strings.TrimSpace(text)
	if text == "" || strings.EqualFold(text, "off") || strings.EqualFold(text, "none") || text == "0" {
		return spec, nil
	}
	for _, sec := range strings.FieldsFunc(text, func(r rune) bool { return r == ';' || r == '\n' }) {
		sec = strings.TrimSpace(sec)
		if sec == "" {
			continue
		}
		sel := ""
		if i := strings.IndexByte(sec, ':'); i >= 0 && !strings.Contains(sec[:i], "=") {
			var err error
			if sel, err = netsimSelector(sec[:i]); err != nil {
				return nil, err
			}
			sec = sec[i+1:]
		}
		for _, item := range strings.Split(sec, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			key, val, hasVal := strings.Cut(item, "=")
			key = strings.ToLower(strings.TrimSpace(key))
			val = strings.TrimSpace(val)
			if !hasVal {
				if key == "off" || key == "none" {
					spec.sections[sel] = append(spec.sections[sel], netsimAssign{"off", ""})
					continue
				}
				preset, ok := netsimPresets[key]
				if !ok {
					return nil, fmt.Errorf("netsim: unknown preset %q (presets: %s)", key, netsimPresetNames())
				}
				spec.sections[sel] = append(spec.sections[sel], netsimAssign{"off", ""})
				for _, p := range strings.Split(preset, ",") {
					k, v, _ := strings.Cut(p, "=")
					spec.sections[sel] = append(spec.sections[sel], netsimAssign{k, v})
				}
				continue
			}
			if key == "seed" {
				n, err := strconv.ParseUint(val, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("netsim: seed %q is not a number", val)
				}
				spec.seed, spec.seedSet = n, true
				continue
			}
			var scratch netsimProfile
			if err := scratch.set(key, val); err != nil {
				return nil, err
			}
			spec.sections[sel] = append(spec.sections[sel], netsimAssign{key, val})
		}
	}
	return spec, nil
}

func netsimPresetNames() string {
	names := make([]string, 0, len(netsimPresets))
	for n := range netsimPresets {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// netsimSelector normalizes a section selector to "path", "path.dir",
// ".dir" or "".
func netsimSelector(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	path, dir, hasDir := strings.Cut(s, ".")
	switch path {
	case "in", "down", "out", "up":
		if hasDir {
			return "", fmt.Errorf("netsim: bad selector %q", s)
		}
		path, dir, hasDir = "", path, true
	case "all", "*":
		path = ""
	}
	if !netsimSections[path] {
		return "", fmt.Errorf("netsim: unknown path %q (paths: udp, ws, watch, tcp, all)", path)
	}
	if !hasDir {
		return path, nil
	}
	switch dir {
	case "in", "down":
		return path + ".in", nil
	case "out", "up":
		return path + ".out", nil
	}
	return "", fmt.Errorf("netsim: unknown direction %q (in or out)", dir)
}

// profile returns the effective profile of one direction of a section:
// the assignments for all kinds, then all kinds in that direction, then the
// section's, then the section's in that direction, later ones overriding.
// So the more specific selector wins whatever the order of the sections:
// "udp:lat=50;lat=10" gives udp 50 ms.
func (s *netsimSpec) profile(section string, dir int) (netsimProfile, error) {
	d := ".in"
	if dir == netsimDirOut {
		d = ".out"
	}
	p := netsimProfile{Queue: netsimDefaultQueue}
	keys := []string{"", d}
	if section != "" {
		keys = append(keys, section, section+d)
	}
	for _, k := range keys {
		for _, a := range s.sections[k] {
			if err := p.set(a.key, a.val); err != nil {
				return p, err
			}
		}
	}
	return p, nil
}

// has reports whether any section names path.
func (s *netsimSpec) has(path string) bool {
	return s.names(path, netsimDirIn) || s.names(path, netsimDirOut)
}

// names reports whether a section names one direction of path.
func (s *netsimSpec) names(path string, dir int) bool {
	d := ".in"
	if dir == netsimDirOut {
		d = ".out"
	}
	return len(s.sections[path]) > 0 || len(s.sections[path+d]) > 0
}

// set applies one key=value to p.
func (p *netsimProfile) set(key, val string) error {
	var err error
	switch strings.ToLower(key) {
	case "off", "none":
		*p = netsimProfile{Queue: netsimDefaultQueue}
	case "lat", "latency", "delay", "lag":
		p.Latency, err = netsimDuration(val)
	case "jitter":
		p.Jitter, err = netsimDuration(val)
	case "reorder":
		var on bool
		on, err = netsimBool(val)
		p.NoReorder = !on
	case "loss", "drop":
		p.Loss, err = netsimPercent(val)
	case "burst":
		p.Burst, err = strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err == nil && (p.Burst < 0 || math.IsNaN(p.Burst) || math.IsInf(p.Burst, 0)) {
			err = errors.New("must be 0 or more")
		}
	case "dup", "duplicate":
		p.Dup, err = netsimPercent(val)
	case "bw", "bandwidth", "rate":
		p.Bandwidth, err = netsimBandwidth(val)
	case "queue":
		p.Queue, err = netsimDuration(val)
	case "outage":
		a, b, ok := strings.Cut(val, "/")
		if !ok {
			return fmt.Errorf("netsim: outage=%q: want <ms>/<every ms>, e.g. outage=500/10000", val)
		}
		if p.OutageFor, err = netsimDuration(a); err == nil {
			p.OutageGap, err = netsimDuration(b)
		}
		if err == nil && p.OutageFor > 0 && p.OutageGap <= p.OutageFor {
			err = errors.New("the period must be longer than the outage")
		}
	default:
		return fmt.Errorf("netsim: unknown key %q (keys: lat, jitter, reorder, loss, burst, dup, bw, queue, outage, seed)", key)
	}
	if err != nil {
		return fmt.Errorf("netsim: %s=%q: %v", key, val, err)
	}
	return nil
}

// netsimDuration reads milliseconds ("80"), or a Go duration ("80ms", "1.5s").
func netsimDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if f < 0 || math.IsNaN(f) || f > 3.6e6 {
			return 0, errors.New("out of range")
		}
		return time.Duration(f * float64(time.Millisecond)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, errors.New("want milliseconds, or a duration such as 80ms or 1.5s")
	}
	return d, nil
}

func netsimPercent(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "%"), 64)
	if err != nil || f < 0 || f > 100 || math.IsNaN(f) {
		return 0, errors.New("want a percentage from 0 to 100")
	}
	return f / 100, nil
}

func netsimBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "on", "yes", "true":
		return true, nil
	case "0", "off", "no", "false":
		return false, nil
	}
	return false, errors.New("want 0 or 1")
}

// netsimBandwidth reads a rate in bytes per second: a plain number or a k, m
// or g suffix counts bits (256, 256k: 256 kbit/s; 2m: 2 Mbit/s), and a kB or
// MB suffix counts bytes (32kB: 32 kilobytes/s).
func netsimBandwidth(s string) (float64, error) {
	s = strings.TrimSpace(s)
	mult := 1000.0 / 8 // plain numbers are kbit/s
	switch {
	case strings.HasSuffix(s, "kB") || strings.HasSuffix(s, "KB"):
		mult, s = 1000, s[:len(s)-2]
	case strings.HasSuffix(s, "MB"):
		mult, s = 1e6, s[:len(s)-2]
	default:
		low := strings.ToLower(s)
		low = strings.TrimSuffix(strings.TrimSuffix(low, "bps"), "bit")
		switch {
		case strings.HasSuffix(low, "k"):
			mult, low = 1000.0/8, low[:len(low)-1]
		case strings.HasSuffix(low, "m"):
			mult, low = 1e6/8, low[:len(low)-1]
		case strings.HasSuffix(low, "g"):
			mult, low = 1e9/8, low[:len(low)-1]
		}
		s = low
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("want a rate such as 256k (kbit/s), 2m (Mbit/s) or 32kB (kilobytes/s)")
	}
	return f * mult, nil
}

// netsimShaper decides each packet's fate on one link: lost, or delivered
// once or twice and when. It is pure (the caller gives the time), so tests
// drive it with a fake clock.
type netsimShaper struct {
	p      netsimProfile
	stream bool
	rng    *rand.Rand
	epoch  time.Time // the origin of the outage windows

	bad         bool      // Gilbert-Elliott: in a loss burst
	busyUntil   time.Time // the bandwidth cap's link is busy until then
	lastDeliver time.Time // in-order links never deliver before this

	stats netsimStats
}

type netsimStats struct {
	Packets, Bytes, Lost, Outage, QueueDrop, Dup, Retrans uint64
}

func newNetsimShaper(p netsimProfile, stream bool, seed1, seed2 uint64, epoch time.Time) *netsimShaper {
	return &netsimShaper{p: p, stream: stream, rng: rand.New(rand.NewPCG(seed1, seed2)), epoch: epoch}
}

// inOutage reports whether t falls in an outage window, and when the window
// ends: the last OutageFor of each OutageGap since the epoch.
func (s *netsimShaper) inOutage(t time.Time) (bool, time.Time) {
	p := s.p
	if p.OutageFor <= 0 || p.OutageGap <= 0 {
		return false, time.Time{}
	}
	since := t.Sub(s.epoch)
	if since < 0 {
		return false, time.Time{}
	}
	period := since / p.OutageGap
	into := since - period*p.OutageGap
	if into < p.OutageGap-p.OutageFor {
		return false, time.Time{}
	}
	return true, s.epoch.Add((period + 1) * p.OutageGap)
}

// lose decides whether the next packet is lost: independently, or in
// bursts (a two-state Gilbert-Elliott chain whose bad state loses every
// packet, with the profile's average loss and mean burst length).
func (s *netsimShaper) lose() bool {
	loss := s.p.Loss
	if loss <= 0 {
		return false
	}
	if loss >= 1 {
		return true
	}
	if s.p.Burst <= 1 {
		return s.rng.Float64() < loss
	}
	r := 1 / s.p.Burst                // bad -> good
	g := math.Min(1, loss*r/(1-loss)) // good -> bad: stationary loss = g/(g+r)
	lost := s.bad
	if s.bad {
		s.bad = s.rng.Float64() >= r
	} else {
		s.bad = s.rng.Float64() < g
	}
	return lost
}

// delay is one packet's latency plus its jitter, never negative.
func (s *netsimShaper) delay() time.Duration {
	d := s.p.Latency
	if j := s.p.Jitter; j > 0 {
		d += time.Duration((s.rng.Float64()*2 - 1) * float64(j))
	}
	if d < 0 {
		d = 0
	}
	return d
}

// plan decides the fate of one packet of size bytes sent at now: n is how
// many times it is delivered (0: lost), at[:n] when.
func (s *netsimShaper) plan(now time.Time, size int) (at [2]time.Time, n int) {
	s.stats.Packets++
	s.stats.Bytes += uint64(size)
	p := s.p
	var penalty time.Duration
	if out, end := s.inOutage(now); out {
		if !s.stream {
			s.stats.Outage++
			return at, 0
		}
		// A stream stalls: its segment gets through once the link is back.
		now = end
	}
	if s.lose() {
		if !s.stream {
			s.stats.Lost++
			return at, 0
		}
		// TCP resends it after a retransmission timeout, and holds back
		// everything behind it until then.
		s.stats.Retrans++
		penalty = max(200*time.Millisecond, 2*(p.Latency+p.Jitter))
	}
	base := now
	if p.Bandwidth > 0 {
		start := now
		if s.busyUntil.After(start) {
			start = s.busyUntil
		}
		if !s.stream && start.Sub(now) > p.Queue {
			s.stats.QueueDrop++
			return at, 0
		}
		s.busyUntil = start.Add(time.Duration(float64(size) / p.Bandwidth * float64(time.Second)))
		base = s.busyUntil
	}
	t := base.Add(s.delay() + penalty)
	ordered := s.stream || p.NoReorder
	if ordered && t.Before(s.lastDeliver) {
		t = s.lastDeliver
	}
	if ordered {
		s.lastDeliver = t
	}
	at[0], n = t, 1
	if !s.stream && p.Dup > 0 && s.rng.Float64() < p.Dup {
		s.stats.Dup++
		extra := time.Millisecond
		if p.Jitter > 0 {
			extra += time.Duration(s.rng.Float64() * float64(p.Jitter))
		}
		at[1], n = t.Add(extra), 2
		if ordered {
			s.lastDeliver = at[1]
		}
	}
	return at, n
}

// describe is the link's profile as it applies: a stream has no duplicates
// and no reordering, and its losses are retransmission delays.
func (s *netsimShaper) describe() string {
	if !s.p.active() {
		return "none"
	}
	if !s.stream {
		return s.p.String()
	}
	p := s.p
	p.Dup, p.NoReorder = 0, false
	text := strings.Replace(p.String(), "loss ", "retransmits ", 1)
	return text + " (stream)"
}

// netsimItem is a packet waiting for its delivery time.
type netsimItem struct {
	at      time.Time
	seq     uint64
	pkt     []byte
	deliver func([]byte)
}

// netsimQueue orders waiting packets by delivery time, then by submission.
type netsimQueue []netsimItem

func (q netsimQueue) Len() int { return len(q) }
func (q netsimQueue) Less(i, j int) bool {
	if !q[i].at.Equal(q[j].at) {
		return q[i].at.Before(q[j].at)
	}
	return q[i].seq < q[j].seq
}
func (q netsimQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *netsimQueue) Push(x any)   { *q = append(*q, x.(netsimItem)) }
func (q *netsimQueue) Pop() any {
	old := *q
	it := old[len(old)-1]
	old[len(old)-1] = netsimItem{}
	*q = old[:len(old)-1]
	return it
}

// popDue removes and returns, in order, the packets due at now.
func (q *netsimQueue) popDue(now time.Time) []netsimItem {
	var due []netsimItem
	for q.Len() > 0 && !(*q)[0].at.After(now) {
		due = append(due, heap.Pop(q).(netsimItem))
	}
	return due
}

// netsimMaxQueued bounds what one link holds back (bytes): beyond it,
// packets are dropped, so a long outage on a stream cannot eat memory.
const netsimMaxQueued = 64 << 20

// netsimLink shapes one direction of one kind of traffic: submit hands it a
// packet and the function that delivers it, which its goroutine calls at the
// packet's time (in time order; packets due together in submission order).
type netsimLink struct {
	name string
	mu   sync.Mutex
	sh   *netsimShaper
	// alt, on a websocket link, decides the fate of the watch stream's
	// messages (submitFrame) when a watch section names the link's
	// direction; nil: sh decides for them too. The two shapers share the
	// link's one ordered stream (last), as a TCP connection has one.
	alt  *netsimShaper
	last time.Time
	q    netsimQueue
	seq  uint64
	held int // bytes queued
	// batch is the lowest submission number of the packets the goroutine
	// is delivering, 0 when it delivers none (drain).
	batch uint64

	wake  chan struct{}
	start sync.Once
	full  atomic.Bool
}

func newNetsimLink(name string, sh *netsimShaper) *netsimLink {
	return &netsimLink{name: name, sh: sh, wake: make(chan struct{}, 1)}
}

// submit takes ownership of pkt.
func (l *netsimLink) submit(pkt []byte, deliver func([]byte)) {
	l.submitAs(pkt, false, deliver)
}

// submitFrame submits a websocket text frame: alt decides a watch message's
// fate when the link has one.
func (l *netsimLink) submitFrame(frame []byte, deliver func([]byte)) {
	l.submitAs(frame, l.alt != nil && netsimIsWatchFrame(frame), deliver)
}

func (l *netsimLink) submitAs(pkt []byte, watch bool, deliver func([]byte)) {
	l.start.Do(func() { go l.run() })
	now := time.Now()
	l.mu.Lock()
	sh := l.sh
	if watch && l.alt != nil {
		sh = l.alt
	}
	at, n := sh.plan(now, len(pkt))
	if l.alt != nil {
		// One stream: nothing overtakes what was sent before it.
		for i := 0; i < n; i++ {
			if at[i].Before(l.last) {
				at[i] = l.last
			}
			l.last = at[i]
		}
	}
	if n > 0 && l.held+len(pkt)*n > netsimMaxQueued {
		n = 0
		if !l.full.Swap(true) {
			log.Printf("netsim %s: more than %d MB held back; dropping", l.name, netsimMaxQueued>>20)
		}
	}
	for i := 0; i < n; i++ {
		b := pkt
		if i > 0 {
			b = append([]byte(nil), pkt...)
		}
		l.seq++
		heap.Push(&l.q, netsimItem{at: at[i], seq: l.seq, pkt: b, deliver: deliver})
		l.held += len(b)
	}
	l.mu.Unlock()
	if n > 0 {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

func (l *netsimLink) run() {
	timer := time.NewTimer(time.Hour)
	for {
		l.mu.Lock()
		due := l.q.popDue(time.Now())
		l.batch = 0
		for _, it := range due {
			l.held -= len(it.pkt)
			if l.batch == 0 || it.seq < l.batch {
				l.batch = it.seq
			}
		}
		var next time.Time
		if len(due) == 0 && l.q.Len() > 0 {
			next = l.q[0].at
		}
		l.mu.Unlock()
		if len(due) > 0 {
			for _, it := range due {
				it.deliver(it.pkt)
			}
			continue
		}
		wait := time.Hour
		if !next.IsZero() {
			wait = time.Until(next)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		select {
		case <-timer.C:
		case <-l.wake:
		}
	}
}

func (l *netsimLink) snapshot() netsimStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sh.stats
}

func (l *netsimLink) altSnapshot() netsimStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.alt.stats
}

// netsimDrainMax bounds how long closing a shaped socket waits for what was
// sent on it (drain).
const netsimDrainMax = 2 * time.Second

// drain waits until the link has delivered everything submitted to it so
// far, or dropped it, for at most the latest such packet's delivery time
// (and netsimDrainMax). Closing a shaped socket calls it first: data a real
// network has taken is still delivered after the sender closes its socket
// (the farewells a session sends as it ends, a websocket's last messages).
// It must not be called from the link's own deliveries. nil: nothing.
func (l *netsimLink) drain() {
	if l == nil {
		return
	}
	l.mu.Lock()
	last := l.seq
	var latest time.Time
	for _, it := range l.q {
		if it.seq <= last && it.at.After(latest) {
			latest = it.at
		}
	}
	busy := l.batch != 0 && l.batch <= last
	l.mu.Unlock()
	if latest.IsZero() && !busy {
		return
	}
	limit := time.Now().Add(netsimDrainMax)
	if t := latest.Add(50 * time.Millisecond); !latest.IsZero() && t.Before(limit) {
		limit = t
	}
	for l.pending(last) && time.Now().Before(limit) {
		time.Sleep(2 * time.Millisecond)
	}
}

// pending reports whether a packet submitted up to number last is still
// queued or being delivered.
func (l *netsimLink) pending(last uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.batch != 0 && l.batch <= last {
		return true
	}
	for _, it := range l.q {
		if it.seq <= last {
			return true
		}
	}
	return false
}

// netsimPair is the two directions of one kind; either may be nil.
type netsimPair struct {
	in, out *netsimLink
}

// netsim holds the links of the active profile (nil: the simulator is off).
var netsim *netsimState

type netsimState struct {
	spec  string
	seed  uint64
	pairs [netsimKinds]*netsimPair
}

// netsimPairFor returns the links of kind k, nil when nothing shapes it.
// The watch kind is nil without a watch section: the caller then uses the
// carrier's (udp). With one, it is always there, each direction resolved:
// the watch link, the udp link for a direction no watch section names, or
// nil for an unshaped direction.
func netsimPairFor(k netsimKind) *netsimPair {
	s := netsim
	if s == nil {
		return nil
	}
	return s.pairs[k]
}

// netsimSetup turns the simulator on for spec (flag, else env, else config),
// logs the active profile, and returns an error for a bad spec.
func netsimSetup(flag, env, cfg string) error {
	text, from := flag, "-netsim"
	if strings.TrimSpace(text) == "" {
		text, from = env, "IKEMEN_NETSIM"
	}
	if strings.TrimSpace(text) == "" {
		text, from = cfg, "[Debug] NetSim"
	}
	st, err := newNetsimState(text, time.Now())
	if err != nil {
		return err
	}
	netsim = st
	if st == nil {
		return nil
	}
	log.Printf("netsim: ON from %s %q, seed %d (add seed=%d to repeat this run)", from, text, st.seed, st.seed)
	for k := netsimKind(0); k < netsimKinds; k++ {
		pr := st.pairs[k]
		if pr == nil {
			continue
		}
		for d, l := range []*netsimLink{pr.in, pr.out} {
			dir := []string{"in", "out"}[d]
			switch {
			case k == netsimWatchUDP && l != nil && l == st.pairs[netsimUDP].link(d):
				log.Printf("netsim: %-9s %-3s as udp", k, dir)
			case k == netsimWatchUDP && l == nil:
				log.Printf("netsim: %-9s %-3s none", k, dir)
			case l != nil:
				log.Printf("netsim: %-9s %-3s %s", k, dir, l.sh.describe())
				if l.alt != nil {
					log.Printf("netsim: %-9s %-3s %s", "watch/ws", dir, l.alt.describe())
				}
			}
		}
	}
	go st.report()
	return nil
}

// newNetsimState builds the links of spec; nil when spec shapes nothing.
func newNetsimState(text string, epoch time.Time) (*netsimState, error) {
	spec, err := parseNetsimSpec(text)
	if err != nil {
		return nil, err
	}
	st := &netsimState{spec: text, seed: spec.seed}
	if !spec.seedSet {
		st.seed = uint64(epoch.UnixNano()) & (1<<53 - 1)
	}
	active := false
	for k := netsimKind(0); k < netsimKinds; k++ {
		sec := k.section()
		if sec == "watch" {
			continue // below, once the carriers' links exist
		}
		pr := &netsimPair{}
		for d := 0; d < 2; d++ {
			p, err := spec.profile(sec, d)
			if err != nil {
				return nil, err
			}
			if !p.active() {
				continue
			}
			sh := newNetsimShaper(p, k.stream(), st.seed, uint64(k)*2+uint64(d)+1, epoch)
			l := newNetsimLink(fmt.Sprintf("%s %s", k, []string{"in", "out"}[d]), sh)
			if d == netsimDirIn {
				pr.in = l
			} else {
				pr.out = l
			}
		}
		if pr.in != nil || pr.out != nil {
			st.pairs[k] = pr
			active = true
		}
	}
	if spec.has("watch") {
		// Each direction of the watch stream on its own: the watch profile
		// where a watch section names the direction (nothing when that
		// profile is inactive, as after "watch:off"), else the carrier's.
		wp := &netsimPair{}
		for d := 0; d < 2; d++ {
			dir := []string{"in", "out"}[d]
			if !spec.names("watch", d) {
				wp.setLink(d, st.pairs[netsimUDP].link(d))
				continue
			}
			p, err := spec.profile("watch", d)
			if err != nil {
				return nil, err
			}
			if p.active() {
				sh := newNetsimShaper(p, false, st.seed, uint64(netsimWatchUDP)*2+uint64(d)+1, epoch)
				wp.setLink(d, newNetsimLink("watch/udp "+dir, sh))
				active = true
			}
			// The websocket's watch messages: a second shaper on the ws
			// link of that direction (an unshaped one when the watch profile
			// is inactive), which then takes every frame so that the stream
			// stays in order.
			alt := newNetsimShaper(p, true, st.seed, uint64(netsimKinds)*2+uint64(d)+1, epoch)
			ws := st.pairs[netsimWS].link(d)
			if ws == nil {
				if !p.active() {
					continue // nothing shapes this direction of the websocket
				}
				ws = newNetsimLink("ws "+dir, newNetsimShaper(netsimProfile{Queue: netsimDefaultQueue}, true, st.seed, uint64(netsimWS)*2+uint64(d)+1, epoch))
				if st.pairs[netsimWS] == nil {
					st.pairs[netsimWS] = &netsimPair{}
				}
				st.pairs[netsimWS].setLink(d, ws)
				active = true
			}
			ws.alt = alt
		}
		st.pairs[netsimWatchUDP] = wp
	}
	if !active {
		return nil, nil
	}
	return st, nil
}

// link returns the pair's link of direction d; nil for a nil pair.
func (pr *netsimPair) link(d int) *netsimLink {
	if pr == nil {
		return nil
	}
	if d == netsimDirIn {
		return pr.in
	}
	return pr.out
}

func (pr *netsimPair) setLink(d int, l *netsimLink) {
	if d == netsimDirIn {
		pr.in = l
	} else {
		pr.out = l
	}
}

// report logs what each link did, every 30 s while traffic flows.
func (st *netsimState) report() {
	last := map[string]netsimStats{}
	for range time.Tick(30 * time.Second) {
		logStats := func(name string, s netsimStats) {
			if s.Packets == last[name].Packets {
				return
			}
			last[name] = s
			log.Printf("netsim %s: %d packets (%d B), lost %d, outage %d, queue drops %d, dup %d, retransmits %d",
				name, s.Packets, s.Bytes, s.Lost, s.Outage, s.QueueDrop, s.Dup, s.Retrans)
		}
		for k := netsimKind(0); k < netsimKinds; k++ {
			pr := st.pairs[k]
			if pr == nil {
				continue
			}
			for d, l := range []*netsimLink{pr.in, pr.out} {
				if l == nil || (k == netsimWatchUDP && l == st.pairs[netsimUDP].link(d)) {
					continue // the udp link's own line covers it
				}
				logStats(l.name, l.snapshot())
				if l.alt != nil {
					logStats(l.name+" watch messages", l.altSnapshot())
				}
			}
		}
	}
}

// netsimWSLink returns the link that shapes direction d of the websocket's
// text frames, nil when nothing does. Every frame of that direction goes
// through it (submitFrame), the watch stream's messages too, so they stay
// in the order the websocket carried them and are handled on one goroutine.
func netsimWSLink(d int) *netsimLink {
	return netsimPairFor(netsimWS).link(d)
}

// netsimIsWatchFrame reports whether a realtime message carries the watch
// stream: match data with a replay op code, sent or received.
func netsimIsWatchFrame(frame []byte) bool {
	head := frame[:min(len(frame), 96)]
	if !bytes.Contains(head, []byte(`"match_data`)) {
		return false
	}
	var env struct {
		Recv *struct {
			Op nakamaInt64 `json:"op_code"`
		} `json:"match_data"`
		Send *struct {
			Op nakamaInt64 `json:"op_code"`
		} `json:"match_data_send"`
	}
	if json.Unmarshal(frame, &env) != nil {
		return false
	}
	var op uint32
	switch {
	case env.Recv != nil:
		op = uint32(env.Recv.Op)
	case env.Send != nil:
		op = uint32(env.Send.Op)
	default:
		return false
	}
	switch op {
	case nakamaReplayHeaderOp, nakamaReplayChunkOp, nakamaReplayEndOp, nakamaReplayResetOp:
		return true
	}
	return false
}

// netsimPacketConn shapes a net.PacketConn (legacy -ip rollback's GGPO
// socket). Every datagram it reads came through the in link.
type netsimPacketConn struct {
	net.PacketConn
	in, out *netsimLink

	queue chan netsimDatagram
	done  chan struct{}
	once  sync.Once
	start sync.Once

	dlMu     sync.Mutex
	deadline time.Time
	dlNotify chan struct{}
}

type netsimDatagram struct {
	b    []byte
	from net.Addr
}

// netsimWrapPacketConn returns c shaped by pr (c itself when pr is nil).
func netsimWrapPacketConn(c net.PacketConn, pr *netsimPair) net.PacketConn {
	if pr == nil || c == nil {
		return c
	}
	return &netsimPacketConn{PacketConn: c, in: pr.in, out: pr.out,
		queue: make(chan netsimDatagram, 1024), done: make(chan struct{}), dlNotify: make(chan struct{})}
}

func (c *netsimPacketConn) readLoop() {
	buf := make([]byte, 64*1024)
	for {
		n, from, err := c.PacketConn.ReadFrom(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			c.Close()
			return
		}
		c.in.submit(append([]byte(nil), buf[:n]...), func(b []byte) {
			select {
			case c.queue <- netsimDatagram{b, from}:
			default: // full, as a congested socket would drop
			}
		})
	}
}

func (c *netsimPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	if c.in == nil {
		return c.PacketConn.ReadFrom(b)
	}
	c.start.Do(func() { go c.readLoop() })
	for {
		c.dlMu.Lock()
		deadline, notify := c.deadline, c.dlNotify
		c.dlMu.Unlock()
		var timeout <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case d := <-c.queue:
			if timer != nil {
				timer.Stop()
			}
			return copy(b, d.b), d.from, nil
		case <-c.done:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-timeout:
			return 0, nil, os.ErrDeadlineExceeded
		case <-notify:
			if timer != nil {
				timer.Stop()
			}
		}
	}
}

func (c *netsimPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	if c.out == nil {
		return c.PacketConn.WriteTo(b, addr)
	}
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	conn := c.PacketConn
	c.out.submit(append([]byte(nil), b...), func(p []byte) { _, _ = conn.WriteTo(p, addr) })
	return len(b), nil
}

// Close stops reads at once, and closes the socket once what was written
// to it is out (netsimLink.drain).
func (c *netsimPacketConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		c.out.drain()
		err = c.PacketConn.Close()
	})
	return err
}

func (c *netsimPacketConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

func (c *netsimPacketConn) SetReadDeadline(t time.Time) error {
	if c.in == nil {
		return c.PacketConn.SetReadDeadline(t)
	}
	c.dlMu.Lock()
	c.deadline = t
	close(c.dlNotify)
	c.dlNotify = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}

// netsimConn shapes a stream (legacy -ip netplay's TCP connection): writes
// go out through the out link, in order, and reads see the bytes the in link
// let through. Deadlines on the shaped directions are kept here.
type netsimConn struct {
	net.Conn
	in, out *netsimLink

	mu       sync.Mutex
	buf      []byte
	rerr     error
	closed   bool
	deadline time.Time
	notify   chan struct{}
	start    sync.Once
	werr     atomic.Pointer[error]
}

// netsimWrapConn returns c shaped by the tcp links (c itself when off).
func netsimWrapConn(c net.Conn) net.Conn {
	pr := netsimPairFor(netsimTCP)
	if pr == nil || c == nil {
		return c
	}
	return &netsimConn{Conn: c, in: pr.in, out: pr.out, notify: make(chan struct{}, 1)}
}

func (c *netsimConn) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *netsimConn) readLoop() {
	for {
		chunk := make([]byte, 16*1024)
		n, err := c.Conn.Read(chunk)
		if n > 0 {
			c.in.submit(chunk[:n], func(b []byte) {
				c.mu.Lock()
				c.buf = append(c.buf, b...)
				c.mu.Unlock()
				c.signal()
			})
		}
		if err != nil {
			// The error comes after the bytes before it (the link is in order).
			c.in.submit(nil, func([]byte) {
				c.mu.Lock()
				if c.rerr == nil {
					c.rerr = err
				}
				c.mu.Unlock()
				c.signal()
			})
			return
		}
	}
}

func (c *netsimConn) Read(b []byte) (int, error) {
	if c.in == nil {
		return c.Conn.Read(b)
	}
	c.start.Do(func() { go c.readLoop() })
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(b, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		if c.closed {
			c.mu.Unlock()
			return 0, net.ErrClosed
		}
		if c.rerr != nil {
			err := c.rerr
			c.mu.Unlock()
			return 0, err
		}
		deadline := c.deadline
		c.mu.Unlock()
		var timeout <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case <-c.notify:
		case <-timeout:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (c *netsimConn) Write(b []byte) (int, error) {
	if c.out == nil {
		return c.Conn.Write(b)
	}
	if e := c.werr.Load(); e != nil {
		return 0, *e
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	conn := c.Conn
	c.out.submit(append([]byte(nil), b...), func(p []byte) {
		if c.werr.Load() != nil {
			return
		}
		if _, err := conn.Write(p); err != nil {
			c.werr.CompareAndSwap(nil, &err)
		}
	})
	return len(b), nil
}

// Close stops reads at once, and closes the connection once what was
// written to it is out (netsimLink.drain), as a graceful TCP close
// delivers what was sent before it.
func (c *netsimConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.signal()
	c.out.drain()
	return c.Conn.Close()
}

func (c *netsimConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

func (c *netsimConn) SetReadDeadline(t time.Time) error {
	if c.in == nil {
		return c.Conn.SetReadDeadline(t)
	}
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	c.signal()
	return nil
}

func (c *netsimConn) SetWriteDeadline(t time.Time) error {
	if c.out != nil {
		return nil // writes are queued, never blocked
	}
	return c.Conn.SetWriteDeadline(t)
}
