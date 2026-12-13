package room

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// secpVerify checks a signature (BIP 340).
func secpVerify(public, message, sig []byte) bool {
	x := new(big.Int).SetBytes(public)
	c := new(big.Int).Exp(x, big.NewInt(3), secpP)
	c.Add(c, big.NewInt(7)).Mod(c, secpP)
	y := new(big.Int).Exp(c, new(big.Int).Rsh(new(big.Int).Add(secpP, big.NewInt(1)), 2), secpP)
	if new(big.Int).Exp(y, big.NewInt(2), secpP).Cmp(c) != 0 {
		return false
	}
	if y.Bit(0) == 1 {
		y.Sub(secpP, y)
	}
	e := new(big.Int).SetBytes(secpHash("BIP0340/challenge", sig[:32], public, message))
	e.Sub(secpN, e.Mod(e, secpN))
	r := secpAdd(secpMul(new(big.Int).SetBytes(sig[32:]), &secpPoint{secpGx, secpGy}), secpMul(e, &secpPoint{x, y}))
	return r != nil && r.y.Bit(0) == 0 && bytes.Equal(bytes32(r.x), sig[:32])
}

// The test vectors of BIP 340.
func TestSignatures(t *testing.T) {
	for _, v := range [][5]string{
		{"0000000000000000000000000000000000000000000000000000000000000003", "F9308A019258C31049344F85F89D5229B531C845836F99B08601F113BCE036F9", "0000000000000000000000000000000000000000000000000000000000000000", "0000000000000000000000000000000000000000000000000000000000000000", "E907831F80848D1069A5371B402410364BDF1C5F8307B0084C55F1CE2DCA821525F66A4A85EA8B71E482A74F382D2CE5EBEEE8FDB2172F477DF4900D310536C0"},
		{"B7E151628AED2A6ABF7158809CF4F3C762E7160F38B4DA56A784D9045190CFEF", "DFF1D77F2A671C5F36183726DB2341BE58FEAE1DA2DECED843240F7B502BA659", "0000000000000000000000000000000000000000000000000000000000000001", "243F6A8885A308D313198A2E03707344A4093822299F31D0082EFA98EC4E6C89", "6896BD60EEAE296DB48A229FF71DFE071BDE413E6D43F917DC8DCF8C78DE33418906D11AC976ABCCB20B091292BFF4EA897EFCB639EA871CFA95F6DE339E4B0A"},
	} {
		var b [5][]byte
		for i := range v {
			b[i], _ = hex.DecodeString(v[i])
		}
		k := nostrKeyOf(new(big.Int).SetBytes(b[0]))
		if !bytes.Equal(k.public, b[1]) {
			t.Errorf("public key %x", k.public)
		}
		if s := k.sign(b[3], b[2]); !bytes.Equal(s, b[4]) || !secpVerify(b[1], b[3], s) {
			t.Errorf("signature %x", s)
		}
	}
}

// fakeRelay is a relay that checks what it is sent, as real ones do, and
// remembers it.
type fakeRelay struct {
	url string
	t   *testing.T
	mu  sync.Mutex
	// seen are the events, listen the listeners by topic.
	seen   []fakeEvent
	listen map[string]map[chan string]bool
	refuse bool
	ahead  time.Duration // its clock
}

type fakeEvent struct {
	ID, PubKey, Content, Sig string
	Kind                     int
	CreatedAt                int64 `json:"created_at"`
	Tags                     [][]string
}

func startRelay(t *testing.T) *fakeRelay {
	r := &fakeRelay{t: t, listen: map[string]map[chan string]bool{}}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	r.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return r
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nDate: %s\r\nSec-WebSocket-Accept: %s\r\n\r\n", time.Now().Add(f.ahead).UTC().Format(http.TimeFormat), base64.StdEncoding.EncodeToString(sum[:]))
	out, done := make(chan string, 64), make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-out:
				f := []byte{0x81, byte(len(s))}
				if len(s) > 125 {
					f = binary.BigEndian.AppendUint16([]byte{0x81, 126}, uint16(len(s)))
				}
				_, _ = conn.Write(append(f, s...))
			case <-done:
				return
			}
		}
	}()
	for {
		m, err := readMasked(rw.Reader)
		if err != nil {
			return
		}
		var parts []json.RawMessage
		if json.Unmarshal(m, &parts) != nil || len(parts) < 2 {
			continue
		}
		switch string(parts[0]) {
		case `"REQ"`:
			var q struct {
				Kinds []int
				X     []string `json:"#x"`
			}
			_ = json.Unmarshal(parts[2], &q)
			topic := q.X[0]
			f.mu.Lock()
			if f.listen[topic] == nil {
				f.listen[topic] = map[chan string]bool{}
			}
			f.listen[topic][out] = true
			f.mu.Unlock()
			defer func() { f.mu.Lock(); delete(f.listen[topic], out); f.mu.Unlock() }()
			out <- `["EOSE","room"]`
		case `"EVENT"`:
			var e fakeEvent
			if err := json.Unmarshal(parts[1], &e); err != nil {
				f.t.Errorf("event: %v", err)
				return
			}
			f.mu.Lock()
			if f.refuse {
				out <- `["OK","` + e.ID + `",false,"blocked: no"]`
				f.mu.Unlock()
				continue
			}
			f.seen = append(f.seen, e)
			id := sha256.Sum256(fmt.Appendf(nil, `[0,"%s",%d,%d,[["x","%s"]],"%s"]`, e.PubKey, e.CreatedAt, e.Kind, e.Tags[0][1], e.Content))
			pub, _ := hex.DecodeString(e.PubKey)
			sig, _ := hex.DecodeString(e.Sig)
			if hex.EncodeToString(id[:]) != e.ID || len(sig) != 64 || !secpVerify(pub, id[:], sig) || time.Until(time.Unix(e.CreatedAt, 0).Add(-f.ahead)).Abs() > 5*time.Second || e.Kind < 20000 || e.Kind >= 30000 {
				f.t.Errorf("a real relay would not take %+v", e)
			}
			for c := range f.listen[e.Tags[0][1]] {
				select {
				case c <- `["EVENT","room",` + string(parts[1]) + `]`:
				default:
				}
			}
			f.mu.Unlock()
		}
	}
}

// readMasked reads a client's message.
func readMasked(r *bufio.Reader) ([]byte, error) {
	for {
		var head [2]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return nil, err
		}
		n := int(head[1] & 0x7f)
		if n == 126 {
			var b [2]byte
			_, _ = io.ReadFull(r, b[:])
			n = int(binary.BigEndian.Uint16(b[:]))
		}
		b := make([]byte, 4+n)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		for i := range b[4:] {
			b[4+i] ^= b[i&3]
		}
		if head[0]&0x0f == 1 {
			return b[4:], nil
		}
	}
}

// fakeSTUN runs a STUN server on the network.
func fakeSTUN(f *fakeNet) []string { return []string{fakeSTUNAt(f, 1)} }

func fakeSTUNAt(f *fakeNet, n byte) string {
	at := &net.UDPAddr{IP: net.IPv4(50, 0, 0, n).To4(), Port: 3478}
	f.at[at.String()] = func(pkt []byte, from *net.UDPAddr) {
		if len(pkt) != 20 || pkt[0] != 0 || pkt[1] != 1 {
			return
		}
		b := append([]byte{1, 1, 0, 20}, pkt[4:]...)
		b = append(b, 0x80, 0x22, 0, 3, 'a', 'b', 'c', 0)                                           // SOFTWARE, to skip
		b = binary.BigEndian.AppendUint16(append(b, 0, 0x20, 0, 8, 0, 1), uint16(from.Port)^0x2112) // XOR-MAPPED-ADDRESS
		b = binary.BigEndian.AppendUint32(b, binary.BigEndian.Uint32(from.IP.To4())^stunCookie)
		go f.deliver(b, at, from)
	}
	return at.String()
}

// What the relays, and a guest who has the code, can and cannot read.
func TestNotesTellNoAddress(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	relay, stun := startRelay(t), fakeSTUN(f)
	srv := startServer(t)
	key, code, _ := NewRoom()
	config := func(c *fakeConn) Config {
		return Config{Relays: []string{relay.url}, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true, Conn: c}
	}
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(srv), c) },
		config(f.conn("192.168.1.2", 47650, f.router("60.0.0.1", false))))
	host.wait(t, "found", 10*time.Second)
	time.Sleep(time.Second)
	if n := len(relay.seen); n != 0 {
		t.Errorf("the host sent %d notes that nobody asked for", n)
	}
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) },
		config(f.conn("192.168.1.2", 50000, f.router("70.0.0.1", false))))
	guest.wait(t, "ready", 20*time.Second)
	time.Sleep(1500 * time.Millisecond) // the guest hangs up
	relay.mu.Lock()
	defer relay.mu.Unlock()
	plain, _, _ := ParseCode(code)
	keys, _ := deriveKeys(plain)
	if len(relay.listen[keys.host]) != 0 || len(relay.listen[keys.guest]) != 1 {
		t.Errorf("listening: %d guests, %d hosts", len(relay.listen[keys.host]), len(relay.listen[keys.guest]))
	}
	boxes, size := 0, len(relay.seen[0].Content)
	for _, e := range relay.seen {
		all := fmt.Sprintf("%+v", e)
		b, _ := base64.StdEncoding.DecodeString(e.Content)
		all += string(b)
		for _, secret := range []string{"60.0.0.1", "70.0.0.1", "192.168", plain, code} {
			if strings.Contains(all, secret) {
				t.Errorf("a relay can read %s", secret)
			}
		}
		if len(e.Content) != size {
			t.Errorf("notes of %d and %d bytes can be told apart", size, len(e.Content))
		}
		// Who has the code opens the note, but not what is to the host.
		m, _ := newMeeting([]string{}, keys, e.Tags[0][1] == keys.guest, nil)
		n, ok := m.open(e.Content)
		if !ok {
			t.Error("the code does not open the note")
		}
		if n.Box != nil && e.Tags[0][1] == keys.guest {
			boxes++
			other, _ := newKey()
			box, label, _ := addrBox(other, key.PublicKey(), n.Key, key.PublicKey().Bytes(), true)
			if _, ok := openAddrs(box, label, n.Box); ok {
				t.Error("another guest can read a guest's address")
			}
		}
	}
	if boxes == 0 {
		t.Error("no guest told the host its address")
	}
}

// Relays that are down or refuse do not keep players from meeting at
// another, nor does a wrong clock.
func TestRelaysFail(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	good, bad := startRelay(t), startRelay(t)
	bad.refuse, good.ahead = true, -2*time.Hour
	closed := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(closed.Close)
	relays := []string{"ws://127.0.0.1:1", "ws" + strings.TrimPrefix(closed.URL, "http"), "ws://127.0.0.1:2", "ws://127.0.0.1:3", "ws://127.0.0.1:4", bad.url, good.url}
	key, code, _ := NewRoom()
	stun := fakeSTUN(f)
	config := func(c *fakeConn) Config {
		return Config{Relays: relays, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true, Conn: c}
	}
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
		config(f.conn("192.168.1.2", 47650, f.router("60.0.0.1", false))))
	host.wait(t, "found", 15*time.Second)
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) },
		config(f.conn("192.168.1.2", 50000, f.router("70.0.0.1", false))))
	guest.wait(t, "ready", 30*time.Second)
}

// Nobody answers: both sides say so.
func TestNoRelay(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	key, code, _ := NewRoom()
	relays := []string{"ws://127.0.0.1:1"}
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, func(net.Conn) {}, c) },
		Config{Relays: relays, YggdrasilPeers: []string{}, STUN: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil)})
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) },
		Config{Relays: relays, YggdrasilPeers: []string{}, STUN: []string{}, NoLAN: true, Conn: f.conn("60.0.0.2", 50000, nil)})
	host.wait(t, "unfound", meetPatience+3*time.Second)
	guest.wait(t, "unfound", meetPatience+3*time.Second)
}

// A host whose own address nobody can tell it still reaches out to a guest.
func TestHostWithoutSTUN(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	relays := []string{startRelay(t).url}
	key, code, _ := NewRoom()
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
		Config{Relays: relays, YggdrasilPeers: []string{}, STUN: []string{}, NoLAN: true, Conn: f.conn("192.168.1.2", 47650, f.router("60.0.0.1", false))})
	host.wait(t, "found", 10*time.Second)
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) },
		Config{Relays: relays, YggdrasilPeers: []string{}, STUN: fakeSTUN(f), NoLAN: true, Conn: f.conn("60.0.0.2", 50000, nil)})
	guest.wait(t, "ready", 20*time.Second)
}

// Old notes, or made-up ones of somebody who has the code, do not aim the
// room at computers that are not a player's.
func TestNotesNameOnlyPublicAddresses(t *testing.T) {
	c := &Config{}
	for s, want := range map[string]bool{
		"8.8.8.8:5000": true, "8.8.8.8:53": false, "192.168.1.1:5000": false, "127.0.0.1:5000": false,
		"224.0.0.1:5000": false, "255.255.255.255:5000": false, "0.0.0.0:5000": false, "169.254.1.1:5000": false,
	} {
		a, _ := net.ResolveUDPAddr("udp4", s)
		if c.usable(a) != want {
			t.Errorf("%s: %v", s, !want)
		}
	}
}

func FuzzRelay(f *testing.F) {
	f.Add([]byte(`["EVENT","room",{"content":"AAAA"}]`))
	f.Add([]byte(`["OK","",false,"blocked: "]`))
	f.Add([]byte("\x81\x7f\xff\xff\xff\xff\xff\xff\xff\xff"))
	keys, _ := deriveKeys("0000000000000000")
	m, _ := newMeeting([]string{}, keys, true, nil)
	f.Fuzz(func(t *testing.T, b []byte) {
		if content, _, err := relayMessage(b); err == nil {
			m.open(content)
		}
		_, _ = readRelay(bufio.NewReader(bytes.NewReader(b)), func() {}, func([]byte) {})
		var k [32]byte
		_, _ = rand.Read(k[:])
		openAddrs(m.seal, "", b)
	})
}

func FuzzSTUN(f *testing.F) {
	f.Add(append([]byte{1, 1, 0, 12, 0x21, 0x12, 0xa4, 0x42}, make([]byte, 24)...))
	from := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5000}
	f.Fuzz(func(t *testing.T, b []byte) {
		if isSTUN(b) {
			s := newSTUN(nil, nil)
			s.pending[[12]byte(b[8:20])] = stunPending{from.String(), make(chan *net.UDPAddr, 1)}
			s.handle(b, from)
		}
	})
}
