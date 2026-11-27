package main

import (
	"container/heap"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

var netsimT0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func netsimTestShaper(t *testing.T, spec string, stream bool) *netsimShaper {
	t.Helper()
	s, err := parseNetsimSpec(spec)
	if err != nil {
		t.Fatalf("parse %q: %v", spec, err)
	}
	p, err := s.profile("udp", netsimDirOut)
	if err != nil {
		t.Fatal(err)
	}
	return newNetsimShaper(p, stream, 42, 7, netsimT0)
}

func TestNetsimParseSpec(t *testing.T) {
	s, err := parseNetsimSpec("lat=80,jitter=20,loss=2,dup=0.5,bw=256k,outage=500/10000;watch:jitter=60;udp.out:loss=5;in:lat=10;seed=9")
	if err != nil {
		t.Fatal(err)
	}
	if !s.seedSet || s.seed != 9 {
		t.Fatalf("seed = %d (%v)", s.seed, s.seedSet)
	}
	out, _ := s.profile("udp", netsimDirOut)
	if out.Latency != 80*time.Millisecond || out.Jitter != 20*time.Millisecond || out.Loss != 0.05 ||
		out.Dup != 0.005 || out.Bandwidth != 32000 || out.OutageFor != 500*time.Millisecond || out.OutageGap != 10*time.Second {
		t.Fatalf("udp out = %+v", out)
	}
	in, _ := s.profile("udp", netsimDirIn)
	if in.Latency != 10*time.Millisecond || in.Loss != 0.02 {
		t.Fatalf("udp in = %+v", in)
	}
	w, _ := s.profile("watch", netsimDirOut)
	if w.Jitter != 60*time.Millisecond || w.Latency != 80*time.Millisecond || w.Loss != 0.02 {
		t.Fatalf("watch out = %+v", w)
	}
	ws, _ := s.profile("ws", netsimDirOut)
	if ws.Jitter != 20*time.Millisecond || ws.Loss != 0.02 {
		t.Fatalf("ws out = %+v", ws)
	}

	// A preset, then a key that overrides it; a direction alias.
	s, err = parseNetsimSpec("bad,loss=1; up:off")
	if err != nil {
		t.Fatal(err)
	}
	in, _ = s.profile("tcp", netsimDirIn)
	if in.Latency != 70*time.Millisecond || in.Loss != 0.01 || in.Burst != 3 || in.OutageFor != 300*time.Millisecond {
		t.Fatalf("bad,loss=1 in = %+v", in)
	}
	if out, _ := s.profile("tcp", netsimDirOut); out.active() {
		t.Fatalf("up:off left %v", out)
	}

	for _, bad := range []string{"lat=x", "foo=1", "loss=101", "outage=500", "outage=500/400", "nosuchpreset", "udp.sideways:lat=1", "mars:lat=1", "bw=fast", "seed=-1"} {
		if _, err := parseNetsimSpec(bad); err == nil {
			t.Errorf("parse %q: want an error", bad)
		}
	}
	for _, off := range []string{"", "off", "none", "0", "lat=0"} {
		st, err := newNetsimState(off, netsimT0)
		if err != nil || st != nil {
			t.Errorf("%q: state %v, err %v; want off", off, st, err)
		}
	}
}

func TestNetsimBandwidthUnits(t *testing.T) {
	for in, want := range map[string]float64{
		"256": 32000, "256k": 32000, "256kbit": 32000, "2m": 250000, "2Mbps": 250000,
		"1g": 125e6, "32kB": 32000, "32KB": 32000, "1MB": 1e6, "0.5m": 62500,
	} {
		got, err := netsimBandwidth(in)
		if err != nil || got != want {
			t.Errorf("bw=%s: %v %v, want %v", in, got, err, want)
		}
	}
}

func TestNetsimStateKinds(t *testing.T) {
	st, err := newNetsimState("lat=10", netsimT0)
	if err != nil || st == nil {
		t.Fatal(st, err)
	}
	for k := netsimKind(0); k < netsimKinds; k++ {
		watch := k == netsimWatchUDP || k == netsimWatchWS
		if (st.pairs[k] == nil) != watch {
			t.Errorf("%v: pair %v; the watch kinds follow their carrier without a watch section", k, st.pairs[k])
		}
	}
	if !st.pairs[netsimWS].out.sh.stream || st.pairs[netsimUDP].out.sh.stream {
		t.Error("ws must be a stream and udp datagrams")
	}
	st, _ = newNetsimState("udp.in:loss=3;watch:jitter=40", netsimT0)
	if pr := st.pairs[netsimUDP]; pr == nil || pr.in == nil || pr.out != nil {
		t.Fatalf("udp pair %+v: want the in link only", pr)
	}
	if st.pairs[netsimWS] != nil || st.pairs[netsimTCP] != nil {
		t.Fatal("ws and tcp are not shaped")
	}
	if st.pairs[netsimWatchUDP] == nil || !st.pairs[netsimWatchWS].in.sh.stream {
		t.Fatal("watch links missing")
	}
}

func TestNetsimLatencyJitterOrdering(t *testing.T) {
	sh := netsimTestShaper(t, "lat=50", false)
	at, n := sh.plan(netsimT0, 100)
	if n != 1 || at[0] != netsimT0.Add(50*time.Millisecond) {
		t.Fatalf("fixed latency: %v %d", at, n)
	}

	// Jitter: every delay within lat ± jitter, and packets 1 ms apart
	// overtake each other.
	sh = netsimTestShaper(t, "lat=50,jitter=20", false)
	var prev time.Time
	reordered := 0
	for i := 0; i < 2000; i++ {
		now := netsimT0.Add(time.Duration(i) * time.Millisecond)
		at, n := sh.plan(now, 100)
		if n != 1 {
			t.Fatal("jitter must not lose packets")
		}
		d := at[0].Sub(now)
		if d < 30*time.Millisecond || d > 70*time.Millisecond {
			t.Fatalf("delay %v outside 50±20ms", d)
		}
		if at[0].Before(prev) {
			reordered++
		}
		prev = at[0]
	}
	if reordered < 100 {
		t.Fatalf("only %d of 2000 reordered", reordered)
	}

	// reorder=0 and streams keep the order.
	for _, tc := range []struct {
		spec   string
		stream bool
	}{{"lat=50,jitter=20,reorder=0", false}, {"lat=50,jitter=20", true}} {
		sh = netsimTestShaper(t, tc.spec, tc.stream)
		prev = time.Time{}
		for i := 0; i < 2000; i++ {
			now := netsimT0.Add(time.Duration(i) * time.Millisecond)
			at, _ := sh.plan(now, 100)
			if at[0].Before(prev) {
				t.Fatalf("%s stream=%v: packet %d delivered before the previous one", tc.spec, tc.stream, i)
			}
			if at[0].Sub(now) < 30*time.Millisecond {
				t.Fatalf("delay below lat-jitter")
			}
			prev = at[0]
		}
	}
}

func TestNetsimLossRates(t *testing.T) {
	const N = 200000
	sh := netsimTestShaper(t, "loss=2", false)
	lost := 0
	for i := 0; i < N; i++ {
		if _, n := sh.plan(netsimT0.Add(time.Duration(i)*time.Millisecond), 100); n == 0 {
			lost++
		}
	}
	if r := float64(lost) / N; math.Abs(r-0.02) > 0.002 {
		t.Fatalf("independent loss %.4f, want 0.02", r)
	}
	if sh.stats.Lost != uint64(lost) {
		t.Fatalf("stats lost %d, counted %d", sh.stats.Lost, lost)
	}

	// Bursts: the same average loss, in runs of the mean length.
	sh = netsimTestShaper(t, "loss=5,burst=4", false)
	lost, runs, run := 0, 0, 0
	for i := 0; i < N; i++ {
		if _, n := sh.plan(netsimT0.Add(time.Duration(i)*time.Millisecond), 100); n == 0 {
			lost++
			run++
		} else if run > 0 {
			runs++
			run = 0
		}
	}
	if r := float64(lost) / N; math.Abs(r-0.05) > 0.006 {
		t.Fatalf("burst loss %.4f, want 0.05", r)
	}
	if mean := float64(lost) / float64(runs); math.Abs(mean-4) > 0.4 {
		t.Fatalf("mean burst %.2f, want 4", mean)
	}

	// Duplicates.
	sh = netsimTestShaper(t, "dup=1,jitter=5", false)
	dups := 0
	for i := 0; i < N; i++ {
		at, n := sh.plan(netsimT0.Add(time.Duration(i)*time.Millisecond), 100)
		if n == 2 {
			dups++
			if !at[1].After(at[0]) {
				t.Fatal("the copy must come after the original")
			}
		}
	}
	if r := float64(dups) / N; math.Abs(r-0.01) > 0.0015 {
		t.Fatalf("dup rate %.4f, want 0.01", r)
	}

	// A stream loses nothing: a loss is a retransmission delay that holds
	// back what follows.
	sh = netsimTestShaper(t, "lat=20,loss=100", true)
	at, n := sh.plan(netsimT0, 100)
	if n != 1 || at[0].Sub(netsimT0) != 220*time.Millisecond {
		t.Fatalf("stream loss: %v after, n %d; want 20ms + 200ms RTO", at[0].Sub(netsimT0), n)
	}
	sh.p.Loss = 0
	at2, _ := sh.plan(netsimT0.Add(time.Millisecond), 100)
	if at2[0].Before(at[0]) {
		t.Fatal("the stream delivered past a retransmission")
	}
}

func TestNetsimBandwidthPacing(t *testing.T) {
	// 100 kB/s: a 1000-byte packet takes 10 ms on the wire.
	sh := netsimTestShaper(t, "bw=100kB,queue=200", false)
	delivered := 0
	for i := 0; i < 50; i++ {
		at, n := sh.plan(netsimT0, 1000)
		if n == 0 {
			continue
		}
		delivered++
		want := netsimT0.Add(time.Duration(i+1) * 10 * time.Millisecond)
		if at[0] != want {
			t.Fatalf("packet %d at %v, want %v", i, at[0].Sub(netsimT0), want.Sub(netsimT0))
		}
	}
	// The ones that would wait more than 200 ms for the wire are dropped.
	if delivered != 21 || sh.stats.QueueDrop != 29 {
		t.Fatalf("delivered %d, queue drops %d; want 21 and 29", delivered, sh.stats.QueueDrop)
	}
	// Once the queue drains, packets go at once.
	at, n := sh.plan(netsimT0.Add(time.Second), 1000)
	if n != 1 || at[0] != netsimT0.Add(time.Second+10*time.Millisecond) {
		t.Fatalf("after draining: %v", at[0].Sub(netsimT0))
	}
	// A stream queues instead of dropping, and its throughput is the cap.
	sh = netsimTestShaper(t, "bw=100kB,queue=200", true)
	var last time.Time
	for i := 0; i < 100; i++ {
		at, n := sh.plan(netsimT0, 1000)
		if n != 1 {
			t.Fatal("a stream must not drop")
		}
		last = at[0]
	}
	if last != netsimT0.Add(time.Second) {
		t.Fatalf("100 kB at 100 kB/s done at %v, want 1s", last.Sub(netsimT0))
	}
}

func TestNetsimOutageWindows(t *testing.T) {
	sh := netsimTestShaper(t, "outage=500/10000", false)
	for _, tc := range []struct {
		at   time.Duration
		lost bool
	}{
		{0, false}, {9400 * time.Millisecond, false}, {9500 * time.Millisecond, true},
		{9999 * time.Millisecond, true}, {10 * time.Second, false}, {19600 * time.Millisecond, true},
		{20100 * time.Millisecond, false},
	} {
		_, n := sh.plan(netsimT0.Add(tc.at), 100)
		if (n == 0) != tc.lost {
			t.Errorf("at %v: delivered %d, want lost=%v", tc.at, n, tc.lost)
		}
	}
	if sh.stats.Outage != 3 {
		t.Fatalf("outage drops %d, want 3", sh.stats.Outage)
	}
	// A stream stalls until the window ends.
	sh = netsimTestShaper(t, "lat=10,outage=500/10000", true)
	at, n := sh.plan(netsimT0.Add(9600*time.Millisecond), 100)
	if n != 1 || at[0] != netsimT0.Add(10010*time.Millisecond) {
		t.Fatalf("stream in an outage delivered at %v, want 10.01s", at[0].Sub(netsimT0))
	}
}

func TestNetsimDeterministicSeed(t *testing.T) {
	run := func() []time.Time {
		sh := netsimTestShaper(t, "lat=30,jitter=20,loss=10,burst=3,dup=5", false)
		var out []time.Time
		for i := 0; i < 1000; i++ {
			at, n := sh.plan(netsimT0.Add(time.Duration(i)*time.Millisecond), 64)
			out = append(out, at[:n]...)
			out = append(out, time.Time{})
		}
		return out
	}
	a, b := run(), run()
	if len(a) != len(b) {
		t.Fatal("runs differ in length")
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("runs differ at %d", i)
		}
	}
}

func TestNetsimQueueOrder(t *testing.T) {
	var q netsimQueue
	push := func(ms int, seq uint64) {
		heap.Push(&q, netsimItem{at: netsimT0.Add(time.Duration(ms) * time.Millisecond), seq: seq})
	}
	push(30, 1)
	push(10, 2)
	push(20, 3)
	push(10, 4)
	if due := q.popDue(netsimT0.Add(5 * time.Millisecond)); len(due) != 0 {
		t.Fatalf("%d due early", len(due))
	}
	due := q.popDue(netsimT0.Add(20 * time.Millisecond))
	if len(due) != 3 || due[0].seq != 2 || due[1].seq != 4 || due[2].seq != 3 {
		t.Fatalf("due %+v", due)
	}
	if due = q.popDue(netsimT0.Add(time.Hour)); len(due) != 1 || due[0].seq != 1 || q.Len() != 0 {
		t.Fatalf("rest %+v", due)
	}
}

// TestNetsimLinkDelivers runs a link on the real clock: everything arrives,
// in order, no sooner than the latency.
func TestNetsimLinkDelivers(t *testing.T) {
	st, err := newNetsimState("lat=20;seed=1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	l := st.pairs[netsimUDP].out
	got := make(chan int, 10)
	start := time.Now()
	for i := 0; i < 10; i++ {
		i := i
		l.submit([]byte{byte(i)}, func(b []byte) { got <- int(b[0]) })
	}
	for i := 0; i < 10; i++ {
		select {
		case v := <-got:
			if v != i {
				t.Fatalf("got %d, want %d", v, i)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("nothing delivered")
		}
	}
	if e := time.Since(start); e < 20*time.Millisecond {
		t.Fatalf("delivered after %v, before the latency", e)
	}
}

func TestNetsimWatchFrame(t *testing.T) {
	for frame, want := range map[string]bool{
		`{"match_data":{"match_id":"m","op_code":"1229672977","data":"AA=="}}`:                       true,  // chunk op
		`{"cid":"ikemen-1-2","match_data_send":{"data":"AA==","match_id":"m","op_code":1229672976}}`: true,  // header op
		`{"match_data":{"match_id":"m","op_code":"1229673287","data":"AA=="}}`:                       false, // signal
		`{"cid":"x","channel_message_send":{"content":"{}"}}`:                                        false,
		`not json`: false,
	} {
		if got := netsimIsWatchFrame([]byte(frame)); got != want {
			t.Errorf("%s: %v, want %v", frame, got, want)
		}
	}
}

func TestNetsimConnStream(t *testing.T) {
	st, err := newNetsimState("tcp:lat=15;seed=3", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer b.Close()
	pr := st.pairs[netsimTCP]
	c := &netsimConn{Conn: a, in: pr.in, out: pr.out, notify: make(chan struct{}, 1)}
	defer c.Close()

	start := time.Now()
	go func() {
		_, _ = c.Write([]byte("hello "))
		_, _ = c.Write([]byte("world"))
	}()
	buf := make([]byte, 11)
	if _, err := io.ReadFull(b, buf); err != nil || string(buf) != "hello world" {
		t.Fatalf("peer read %q %v", buf, err)
	}
	if time.Since(start) < 15*time.Millisecond {
		t.Fatal("write arrived before the latency")
	}

	// A read deadline still times out while the link holds nothing.
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
	var ne net.Error
	if _, err := c.Read(buf); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("read with deadline: %v, want a timeout", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	go func() { _, _ = b.Write([]byte("pong")) }()
	start = time.Now()
	n, err := io.ReadAtLeast(c, buf, 4)
	if err != nil || string(buf[:n]) != "pong" || time.Since(start) < 15*time.Millisecond {
		t.Fatalf("read %q %v after %v", buf[:n], err, time.Since(start))
	}
	// The peer's close reaches the reader after the data.
	b.Close()
	if _, err := c.Read(buf); err == nil {
		t.Fatal("want the peer's close")
	}
}

func TestNetsimPacketConn(t *testing.T) {
	st, err := newNetsimState("udp:lat=10;seed=5", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback UDP:", err)
	}
	peer, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback UDP:", err)
	}
	defer peer.Close()
	c := netsimWrapPacketConn(raw, st.pairs[netsimUDP])
	defer c.Close()

	start := time.Now()
	if _, err := c.WriteTo([]byte("ping"), peer.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, from, err := peer.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "ping" || time.Since(start) < 10*time.Millisecond {
		t.Fatalf("peer got %q %v after %v", buf[:n], err, time.Since(start))
	}
	start = time.Now()
	_, _ = peer.WriteTo([]byte("pong"), from)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err = c.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "pong" || time.Since(start) < 10*time.Millisecond {
		t.Fatalf("got %q %v after %v", buf[:n], err, time.Since(start))
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
	if _, _, err := c.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("want a deadline error, got %v", err)
	}
}

func TestNetsimProfileString(t *testing.T) {
	s, _ := parseNetsimSpec("bad")
	p, _ := s.profile("", netsimDirIn)
	str := p.String()
	for _, want := range []string{"lat 70ms ±40ms", "loss 5% in bursts of ~3", "dup 1%", "outage 300ms every 15s"} {
		if !strings.Contains(str, want) {
			t.Errorf("%q lacks %q", str, want)
		}
	}
}

// TestNetsimP2PSessionUnderImpairment runs two real P2P sessions on
// loopback through the simulator: the handshake completes despite loss, the
// reliable stream delivers every byte in order, the GGPO channel sees the
// loss, and the measured round trip includes both directions' latency.
func TestNetsimP2PSessionUnderImpairment(t *testing.T) {
	st, err := newNetsimState("udp:lat=15,jitter=5,loss=5,dup=2;seed=11", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	prev := netsim
	netsim = st
	t.Cleanup(func() { netsim = prev })

	p1, err := NewNakamaP2P("netsim-match", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p1.Close()
	p2, err := NewNakamaP2P("netsim-match", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	p1.mu.Lock()
	tok1 := p1.token
	p1.mu.Unlock()
	p2.mu.Lock()
	tok2 := p2.token
	p2.mu.Unlock()
	if err := p1.HandleSignal(P2PSignal{Magic: p2pMagic, MatchID: "netsim-match", Token: tok2, Key: p2.publicKey(),
		Candidates: []P2PCandidate{{Type: "host", Address: "127.0.0.1", Port: p2.LocalPort()}}}); err != nil {
		t.Fatal(err)
	}
	if err := p2.HandleSignal(P2PSignal{Magic: p2pMagic, MatchID: "netsim-match", Token: tok1, Key: p1.publicKey(),
		Candidates: []P2PCandidate{{Type: "host", Address: "127.0.0.1", Port: p1.LocalPort()}}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for p1.State() != "ready" || p2.State() != "ready" {
		if time.Now().After(deadline) {
			t.Fatalf("handshake under impairment: %s / %s", p1.State(), p2.State())
		}
		done := make(chan struct{}, 2)
		go func() { p1.sendPunches(); done <- struct{}{} }()
		go func() { p2.sendPunches(); done <- struct{}{} }()
		<-done
		<-done
	}

	// The reliable stream (KCP) delivers everything, in order.
	type res struct {
		c   net.Conn
		err error
	}
	opened := make(chan res, 1)
	go func() { c, err := p2.OpenStream(); opened <- res{c, err} }()
	s1, err := p1.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	r := <-opened
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.c.Close()
	payload := make([]byte, 64*1024)
	for i := range payload {
		payload[i] = byte(i * 7)
	}
	go func() { _, _ = s1.Write(payload) }()
	_ = r.c.SetReadDeadline(time.Now().Add(15 * time.Second))
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(r.c, got); err != nil {
		t.Fatalf("stream read: %v", err)
	}
	for i := range got {
		if got[i] != payload[i] {
			t.Fatalf("stream byte %d differs", i)
		}
	}

	// The GGPO channel is a datagram channel: it sees the loss (and the
	// duplicates).
	g1, to2, err := p1.OpenGameplay()
	if err != nil {
		t.Fatal(err)
	}
	defer g1.Close()
	g2, _, err := p2.OpenGameplay()
	if err != nil {
		t.Fatal(err)
	}
	defer g2.Close()
	const N = 400
	go func() {
		for i := 0; i < N; i++ {
			_, _ = g1.WriteTo([]byte{byte(i), byte(i >> 8)}, to2)
			time.Sleep(time.Millisecond)
		}
	}()
	seen := map[int]bool{}
	buf := make([]byte, 16)
	for {
		_ = g2.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := g2.ReadFrom(buf)
		if err != nil {
			break
		}
		if n == 2 {
			seen[int(buf[0])|int(buf[1])<<8] = true
		}
	}
	// 5% loss each way is applied once (out on p1, in on p2): ~90% arrive.
	if len(seen) < N*80/100 || len(seen) > N*97/100 {
		t.Fatalf("%d of %d datagrams arrived; want about 90%%", len(seen), N)
	}

	// The round trip the mux measures includes 2 x 15 ms each way.
	deadline = time.Now().Add(10 * time.Second)
	for {
		rtt, samples := p1.RTT()
		if samples >= 2 {
			if rtt < 45*time.Millisecond {
				t.Fatalf("rtt %v with 2 x 15 ms each way", rtt)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no pings answered")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if s := st.pairs[netsimUDP].out.snapshot(); s.Packets == 0 || s.Lost == 0 {
		t.Fatalf("udp out stats %+v", s)
	}
}
