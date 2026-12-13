package server

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The server's end of a WebSocket (RFC 6455), as much as the games use of it.

const (
	wsMaxMessage = 256 << 10
	wsPingEvery  = 15 * time.Second
	wsSilence    = 45 * time.Second
	wsQueue      = 512     // messages to a client that it has not taken yet,
	wsQueueBytes = 1 << 20 // and their size
)

type wsConn struct {
	conn net.Conn
	r    *bufio.Reader
	out  chan []byte  // whole frames
	size atomic.Int64 // of those
	done chan struct{}
	once sync.Once
}

func wsUpgrade(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "a WebSocket is needed", http.StatusBadRequest)
		return nil, errors.New("not a websocket request")
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("the connection cannot be taken over")
	}
	conn, rw, err := h.Hijack()
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	answer := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"
	if _, err := io.WriteString(conn, answer); err != nil {
		_ = conn.Close()
		return nil, err
	}
	c := &wsConn{conn: conn, r: rw.Reader, out: make(chan []byte, wsQueue), done: make(chan struct{})}
	go c.writeLoop()
	return c, nil
}

func (c *wsConn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func wsFrame(op byte, data []byte) []byte {
	f := []byte{0x80 | op}
	switch n := len(data); {
	case n < 126:
		f = append(f, byte(n))
	case n < 1<<16:
		f = binary.BigEndian.AppendUint16(append(f, 126), uint16(n))
	default:
		f = binary.BigEndian.AppendUint64(append(f, 127), uint64(n))
	}
	return append(f, data...)
}

// send queues a frame; a client that does not keep up is let go.
func (c *wsConn) send(op byte, data []byte) {
	f := wsFrame(op, data)
	if c.size.Add(int64(len(f))) > wsQueueBytes {
		c.close()
		return
	}
	select {
	case c.out <- f:
	case <-c.done:
	default:
		c.close()
	}
}

func (c *wsConn) writeLoop() {
	ping := time.NewTicker(wsPingEvery)
	defer ping.Stop()
	defer c.close()
	for {
		var f []byte
		select {
		case <-c.done:
			return
		case f = <-c.out:
			c.size.Add(-int64(len(f)))
		case <-ping.C:
			f = wsFrame(9, nil)
		}
		_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.conn.Write(f); err != nil {
			return
		}
	}
}

// read returns the next text or binary message.
func (c *wsConn) read() ([]byte, error) {
	var message []byte
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(wsSilence))
		var head [2]byte
		if _, err := io.ReadFull(c.r, head[:]); err != nil {
			return nil, err
		}
		n := uint64(head[1] & 0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if head[1]&0x80 == 0 || n > wsMaxMessage || uint64(len(message))+n > wsMaxMessage {
			return nil, errors.New("bad websocket frame")
		}
		var mask [4]byte
		if _, err := io.ReadFull(c.r, mask[:]); err != nil {
			return nil, err
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(c.r, data); err != nil {
			return nil, err
		}
		for i := range data {
			data[i] ^= mask[i&3]
		}
		switch op := head[0] & 0x0f; op {
		case 8:
			return nil, io.EOF
		case 9:
			c.send(10, data)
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
