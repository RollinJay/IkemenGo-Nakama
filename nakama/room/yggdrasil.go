package room

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Arceliar/ironwood/types"
	"github.com/yggdrasil-network/yggdrasil-go/src/core"
)

// When two players cannot connect to each other directly or by the TURN
// server (turn.go), the room's packets go through Yggdrasil (https://yggdrasil-network.github.io/),
// a network of volunteers' computers that pass on what is sealed to
// someone else. This is the last choice: it takes longer than the others,
// which are tried first and go on being tried.
//
// This program is in that network only while it needs it, at a single public
// node (so nobody else's packets pass through here), and listens to nobody
// directly. In it, a computer is known by a key alone; only that node sees
// its address.

// relayPeer is a public node of Yggdrasil, and about where it is: its
// longitude, as a time zone would have it (so one in the south, which is
// not near what is north of it, is moved to the zone most of its neighbours
// are in).
type relayPeer struct {
	uri string
	lon float64
}

// From https://publicpeers.neilalexander.dev/ on 11 December 2026: run for
// anyone, on fast lines, and seldom away.
var defaultRelayPeers = []relayPeer{
	{"tls://leo.node.3dt.net:9003", -120},      // Washington
	{"tls://ygg-wa.incognet.io:8884", -120},    // Washington
	{"tls://mo.us.ygg.triplebit.org:993", -95}, // Missouri
	{"tls://mn.us.ygg.triplebit.org:993", -95}, // Minnesota
	{"tls://ygg-kcmo.incognet.io:8884", -95},   // Missouri
	{"tls://ygg-pa.incognet.io:8884", -75},     // Pennsylvania
	{"tls://marisa.nadeko.net:44442", -75},     // New York
	{"tls://ygg4.mk16.de:1338?key=000000573433e11f23768b078bcdc10b42712a7b131d6d04b82042ffc0c97df0", -75},   // Virginia
	{"tls://us.laerad.top:54001?key=c81bc11f522837d2def65768a2593e30cdfa65de856fa129f1aa18e55ba3a484", -80}, // Georgia
	{"tls://koishi.nadeko.net:44442", -35}, // Chile
	{"tls://ygg2.mk16.de:1338?key=000000d80a2d7b3126ea65c8c08fc751088c491a5cdd47eff11c86fa1e4644ae", 12}, // Germany
	{"tls://ygg.mkg20001.io:443", 12}, // Germany
	{"tls://nl1.route172.de:443?key=000000002643ae27bad63e2a81f1d30554ce9ea634f5990062a9e079e23593cd", 5}, // Netherlands
	{"tls://51.15.204.214:54321", 2},                     // France
	{"tls://uk-lon1.ygg-public-peers.h.wer.ee:17161", 0}, // England
	{"tls://waw01.yggdrasil.hosted-by.skhron.eu:8884?key=030602cee88a761c68f5f14e1dad430f25238a703b69dc382321a38f833035b0", 21}, // Poland
	{"tls://dc.txlyre.website:1337", 25},    // Finland
	{"tls://133.18.201.69:54232", 135},      // Japan
	{"tls://yg-tyo.magicum.net:32333", 135}, // Japan
	{"tls://asia.deinfra.org:15015", 105},   // Singapore
	{"tls://syd.joel.net.au:8443", 155},     // Australia
	{"tls://sirsegv.moe:7676", 150},         // Australia
}

const (
	relayPatience = 8 * time.Second // for a node to answer
	relayNear     = 20.0            // degrees that make no difference
	relayKeys     = 1024            // computers heard of
	relaySettle   = time.Second     // for the network to learn of a newcomer
	relayAnswer   = 5 * time.Second // for another computer to answer, at first
)

// relayIP is the network of the addresses that stand for the keys of
// computers in Yggdrasil: no real computer has one of them.
const relayIP = 240

// yggdrasil is this program's place in the network.
type yggdrasil struct {
	key   ed25519.PrivateKey // nil: a new one each time it joins the network
	peers []string           // in the order to try them
	take  func(pkt []byte, from *net.UDPAddr)
	start chan struct{}
	once  sync.Once
	node  atomic.Pointer[core.Core]

	mu    sync.Mutex
	at    string            // the node we are at, or going to; "" for none
	wish  string            // the one to go to
	asked time.Time         // the first unanswered packet; zero: none, or any was answered
	alive bool              // any was
	mine  ed25519.PublicKey // while it is in the network
	addrs map[string]*net.UDPAddr
	keys  []ed25519.PublicKey // of 240.x.y.z, where x.y.z is the place here
}

func newYggdrasil(key ed25519.PrivateKey, peers []string, room string, take func([]byte, *net.UDPAddr)) *yggdrasil {
	if peers == nil {
		_, east := time.Now().Zone()
		peers = nearRelays(float64(east)/240, room)
	}
	return &yggdrasil{key: key, peers: peers, take: take, start: make(chan struct{}), addrs: map[string]*net.UDPAddr{}}
}

// nearRelays orders the nodes: near ones first, and among those each room
// has an order of its own, the same for all its players, so that they tend
// to be at the same node.
func nearRelays(lon float64, room string) (out []string) {
	far := func(p relayPeer) int {
		d := p.lon - lon
		for d > 180 {
			d -= 360
		}
		for d < -180 {
			d += 360
		}
		return int(max(d, -d) / relayNear)
	}
	order := func(p relayPeer) []byte {
		sum := sha256.Sum256([]byte(room + p.uri))
		return sum[:]
	}
	list := slices.Clone(defaultRelayPeers)
	slices.SortFunc(list, func(a, b relayPeer) int {
		if d := far(a) - far(b); d != 0 {
			return d
		}
		return bytes.Compare(order(a), order(b))
	})
	for _, p := range list {
		out = append(out, p.uri)
	}
	return out
}

// relayName is a node's name in a note: its address, without the rest.
func relayName(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	return u.Host
}

// begin joins the network, once.
func (y *yggdrasil) begin() {
	y.once.Do(func() {
		y.mu.Lock()
		if y.wish == "" && len(y.peers) > 0 {
			y.wish = y.peers[0]
		}
		y.at = y.wish
		y.mu.Unlock()
		close(y.start)
	})
}

// where is the name of the node we are at, or going to.
func (y *yggdrasil) where() string {
	y.mu.Lock()
	defer y.mu.Unlock()
	return relayName(y.at)
}

// name is who we are in the network, "" before we are in it.
func (y *yggdrasil) name() string {
	if y == nil || y.node.Load() == nil {
		return ""
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return relayPrefix + hex.EncodeToString(y.mine)
}

// named is the address that stands for who has that name; nil: it is none.
func (y *yggdrasil) named(name string) *net.UDPAddr {
	key, err := hex.DecodeString(strings.TrimPrefix(name, relayPrefix))
	if y == nil || err != nil || len(key) != ed25519.PublicKeySize || !strings.HasPrefix(name, relayPrefix) {
		return nil
	}
	return y.address(key)
}

// relayPrefix begins a name in the network, among addresses.
const relayPrefix = "yggdrasil:"

// goTo has us go to the node with that name, if it is a known one: nobody
// in the room can have us connect to a computer of their own.
func (y *yggdrasil) goTo(name string) {
	for _, p := range y.peers {
		if name != "" && relayName(p) == name {
			y.mu.Lock()
			y.wish = p
			y.mu.Unlock()
		}
	}
}

func (y *yggdrasil) run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-y.start:
	}
	patience := relayAnswer
	for n, again := 0, 0; ctx.Err() == nil && len(y.peers) > 0; n++ {
		y.mu.Lock()
		peer := y.wish
		y.wish = ""
		if peer == "" {
			peer = y.peers[n%len(y.peers)]
		}
		y.at = peer
		y.mu.Unlock()
		if y.visit(ctx, peer, patience) {
			// The first packet to a computer is at times lost, and then
			// Yggdrasil (0.5.15) does not greet it again for a minute, but
			// a newcomer it does.
			patience = min(2*patience, time.Minute)
			if again++; again%3 != 0 {
				y.mu.Lock()
				if y.wish == "" {
					y.wish = peer
				}
				y.mu.Unlock()
			}
			continue
		}
		sleep(ctx, time.Second)
	}
}

// visit is at a node until it is gone, or we are to go elsewhere, or (true)
// nobody has answered for a while.
func (y *yggdrasil) visit(ctx context.Context, peer string, patience time.Duration) bool {
	key := y.key
	if key == nil {
		var err error
		if _, key, err = ed25519.GenerateKey(nil); err != nil {
			return false
		}
	}
	cert, err := relayCert(key)
	if err != nil {
		return false
	}
	y.mu.Lock()
	y.asked, y.alive = time.Time{}, false
	y.mine = key.Public().(ed25519.PublicKey)
	y.mu.Unlock()
	node, err := core.New(cert, nil, core.NodeInfoPrivacy(true), core.Peer{URI: peer})
	if err != nil {
		return false
	}
	defer node.Stop()
	defer func() {
		y.node.Store(nil)
	}()
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, from, err := node.ReadFrom(buf)
			if err != nil {
				return
			}
			if key, ok := from.(types.Addr); ok && len(key) == ed25519.PublicKeySize {
				if a := y.address(ed25519.PublicKey(key)); a != nil {
					y.mu.Lock()
					y.alive = true
					y.mu.Unlock()
					y.take(buf[:n], a)
				}
			}
		}
	}()
	last := time.Now()
	var since time.Time
	for sleep(ctx, 100*time.Millisecond) {
		up := false
		for _, p := range node.GetPeers() {
			up = up || p.Up
		}
		y.mu.Lock()
		wish := y.wish
		if wish == peer {
			y.wish = ""
		}
		lost := y.key == nil && !y.alive && !y.asked.IsZero() && time.Since(y.asked) > patience
		y.mu.Unlock()
		if up {
			last = time.Now()
			if since.IsZero() {
				since = last
			}
			if time.Since(since) > relaySettle {
				y.node.Store(node)
			}
		}
		if lost {
			return true
		}
		if time.Since(last) > relayPatience || wish != "" && wish != peer {
			return false
		}
	}
	return false
}

// address is what stands for a computer in the network.
func (y *yggdrasil) address(key ed25519.PublicKey) *net.UDPAddr {
	y.mu.Lock()
	defer y.mu.Unlock()
	a := y.addrs[string(key)]
	if a == nil && len(y.keys) < relayKeys {
		a = &net.UDPAddr{IP: make(net.IP, 4), Port: 1}
		binary.BigEndian.PutUint32(a.IP, relayIP<<24|uint32(len(y.keys)+1))
		y.keys = append(y.keys, slices.Clone(key))
		y.addrs[string(key)] = a
	}
	return a
}

func (y *yggdrasil) write(b []byte, to *net.UDPAddr) error {
	node := y.node.Load()
	if node == nil {
		return nil // as lost on the way
	}
	n := int(binary.BigEndian.Uint32(to.IP.To4())&0xffffff) - 1
	y.mu.Lock()
	var key ed25519.PublicKey
	if n >= 0 && n < len(y.keys) {
		key = y.keys[n]
		if y.asked.IsZero() {
			y.asked = time.Now()
		}
	}
	y.mu.Unlock()
	if key == nil {
		return nil
	}
	_, err := node.WriteTo(b, types.Addr(key))
	return err
}

// relayCert is how the network wants a key.
func relayCert(key ed25519.PrivateKey) (*tls.Certificate, error) {
	c := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{},
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
