package room

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A connection to one of Nostr's relays (NIP-01): JSON messages over a
// WebSocket (RFC 6455). What comes from a relay is a stranger's.

const (
	relayConnect = 10 * time.Second
	relayPing    = 20 * time.Second
	relaySilence = 60 * time.Second
	relayMost    = 64 << 10 // bytes of one message
)

// errRefused: this relay does not let us use it.
var errRefused = errors.New("the relay refused")

var relayHTTP = &http.Client{
	Transport: func() *http.Transport {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Protocols = new(http.Protocols)
		t.Protocols.SetHTTP1(true) // a WebSocket begins in HTTP/1.1
		return t
	}(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type relayConn struct {
	conn  io.ReadWriteCloser
	out   chan []byte   // whole frames
	ahead time.Duration // how far the relay's clock is ahead of ours
}

// send drops the message when the relay does not keep up.
func (r *relayConn) send(op byte, data []byte) {
	select {
	case r.out <- relayFrame(op, data):
	default:
	}
}

func (r *relayConn) now() int64 { return time.Now().Add(r.ahead).Unix() }

func relayFrame(op byte, data []byte) []byte {
	f := []byte{0x80 | op}
	switch n := len(data); {
	case n < 126:
		f = append(f, 0x80|byte(n))
	case n < 1<<16:
		f = binary.BigEndian.AppendUint16(append(f, 0x80|126), uint16(n))
	default:
		f = binary.BigEndian.AppendUint64(append(f, 0x80|127), uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	f = append(f, mask[:]...)
	for i, b := range data {
		f = append(f, b^mask[i&3])
	}
	return f
}

func dialRelay(ctx context.Context, url string) (*relayConn, error) {
	if rest, ok := strings.CutPrefix(url, "ws"); ok {
		url = "http" + rest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	res, err := relayHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	conn, ok := res.Body.(io.ReadWriteCloser)
	if res.StatusCode != http.StatusSwitchingProtocols || !ok || res.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		_ = res.Body.Close()
		return nil, fmt.Errorf("%s: no WebSocket (%s)", url, res.Status)
	}
	r := &relayConn{conn: conn, out: make(chan []byte, 16)}
	// Relays pass on only messages of about now, and a player's clock may be
	// wrong: theirs counts.
	if at, err := http.ParseTime(res.Header.Get("Date")); err == nil {
		if d := time.Until(at); d.Abs() > 5*time.Second {
			r.ahead = d
		}
	}
	return r, nil
}

// visitRelay listens to a topic at a relay until it ends: up when it listens
// to it for us, event with the content of each message.
func visitRelay(ctx context.Context, url, topic string, up func(*relayConn), event func(string)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	slow := time.AfterFunc(relayConnect, cancel)
	defer slow.Stop()
	r, err := dialRelay(ctx, url)
	if err != nil {
		return err
	}
	var once sync.Once
	end := func() { once.Do(func() { _ = r.conn.Close() }) }
	defer end()
	defer context.AfterFunc(ctx, end)()
	go func() {
		defer cancel()
		ping := time.NewTicker(relayPing)
		defer ping.Stop()
		for {
			var f []byte
			select {
			case <-ctx.Done():
				return
			case f = <-r.out:
			case <-ping.C:
				f = relayFrame(9, nil)
			}
			if _, err := r.conn.Write(f); err != nil {
				return
			}
		}
	}()
	r.send(1, fmt.Appendf(nil, `["REQ","room",{"kinds":[%d],"#x":["%s"],"since":%d}]`, nostrKind(topic), topic, r.now()-60))

	silent := time.AfterFunc(relaySilence, cancel)
	defer silent.Stop()
	br := bufio.NewReader(r.conn)
	for {
		m, err := readRelay(br, func() { silent.Reset(relaySilence) }, func(b []byte) { r.send(10, b) })
		if err != nil {
			return err
		}
		content, ready, err := relayMessage(m)
		if err != nil {
			return err
		}
		if ready && slow.Stop() {
			up(r)
		}
		if content != "" {
			event(content)
		}
	}
}

// relayMessage understands a relay's message: the content of an event, or
// that our topic is being listened to.
func relayMessage(m []byte) (content string, ready bool, err error) {
	var parts []json.RawMessage
	var kind string
	if json.Unmarshal(m, &parts) != nil || len(parts) < 2 || json.Unmarshal(parts[0], &kind) != nil {
		return "", false, nil
	}
	switch kind {
	case "EVENT":
		var e struct {
			Content string `json:"content"`
		}
		if len(parts) > 2 && json.Unmarshal(parts[2], &e) == nil {
			return e.Content, false, nil
		}
	case "EOSE":
		return "", true, nil
	case "CLOSED":
		return "", false, errRefused
	case "OK":
		var ok bool
		var why string
		if len(parts) > 3 && json.Unmarshal(parts[2], &ok) == nil && json.Unmarshal(parts[3], &why) == nil && !ok {
			for _, p := range []string{"blocked:", "restricted:", "auth-required:", "pow:"} {
				if strings.HasPrefix(why, p) {
					return "", false, errRefused
				}
			}
		}
	}
	return "", false, nil
}

// readRelay reads the next message.
func readRelay(r *bufio.Reader, alive func(), pong func([]byte)) (message []byte, err error) {
	for {
		var head [2]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return nil, err
		}
		n := uint64(head[1])
		var long [8]byte
		switch n {
		case 126:
			if _, err := io.ReadFull(r, long[6:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(long[:])
		case 127:
			if _, err := io.ReadFull(r, long[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(long[:])
		}
		// (A server's frames have no mask, whose bit would make n too long.)
		if head[1]&0x80 != 0 || n > relayMost || uint64(len(message))+n > relayMost {
			return nil, errors.New("bad websocket frame")
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, err
		}
		alive()
		switch head[0] & 0x0f {
		case 8:
			return nil, io.EOF
		case 9:
			pong(data)
		case 10:
		case 0, 1, 2:
			message = append(message, data...)
			if head[0]&0x80 != 0 {
				return message, nil
			}
		default:
			return nil, errors.New("bad websocket frame")
		}
	}
}
