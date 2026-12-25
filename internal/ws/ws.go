// Package ws is a small WebSocket server (RFC 6455), enough for the terminal.
package ws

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
	"time"
	"unicode/utf8"
)

// Message kinds.
const (
	Text   = 1
	Binary = 2

	opClose = 8
	opPing  = 9
	opPong  = 10

	maxMessage = 1 << 20
	idle       = 75 * time.Second // the page pings well within this
)

// Conn is one open socket.
type Conn struct {
	c  net.Conn
	r  *bufio.Reader
	mu sync.Mutex // guards writes
}

// Upgrade switches an HTTP request to a WebSocket. The caller must already
// have checked who is asking and where the request came from.
func Upgrade(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if r.Method != http.MethodGet || !hasToken(r.Header, "Connection", "upgrade") || !hasToken(r.Header, "Upgrade", "websocket") ||
		r.Header.Get("Sec-WebSocket-Version") != "13" || key == "" {
		http.Error(w, "expected a WebSocket", http.StatusBadRequest)
		return nil, errors.New("not a websocket request")
	}
	c, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "can't open a WebSocket", http.StatusInternalServerError)
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, err = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n"))
	if err != nil {
		c.Close()
		return nil, err
	}
	return &Conn{c: c, r: rw.Reader}, nil
}

func hasToken(h http.Header, name, want string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), want) {
				return true
			}
		}
	}
	return false
}

var errProtocol = errors.New("websocket protocol error")

// Read returns the next whole message, answering pings along the way.
func (c *Conn) Read() (kind int, msg []byte, err error) {
	for {
		_ = c.c.SetReadDeadline(time.Now().Add(idle))
		fin, op, data, err := c.frame(maxMessage - len(msg))
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case opPing:
			if err := c.write(opPong, data); err != nil {
				return 0, nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			_ = c.write(opClose, data[:min(len(data), 2)])
			return 0, nil, io.EOF
		case Text, Binary:
			if kind != 0 {
				return 0, nil, errProtocol
			}
			kind = op
		case 0:
			if kind == 0 {
				return 0, nil, errProtocol
			}
		default:
			return 0, nil, errProtocol
		}
		msg = append(msg, data...)
		if fin {
			if kind == Text && !utf8.Valid(msg) {
				return 0, nil, errProtocol
			}
			return kind, msg, nil
		}
	}
}

func (c *Conn) frame(limit int) (fin bool, op int, data []byte, err error) {
	var h [14]byte
	if _, err = io.ReadFull(c.r, h[:2]); err != nil {
		return
	}
	fin, op = h[0]&0x80 != 0, int(h[0]&0x0f)
	if h[0]&0x70 != 0 || h[1]&0x80 == 0 { // browsers must mask
		return false, 0, nil, errProtocol
	}
	n := uint64(h[1] & 0x7f)
	control := op >= 8
	if control && (n > 125 || !fin) {
		return false, 0, nil, errProtocol
	}
	switch n {
	case 126:
		if _, err = io.ReadFull(c.r, h[:2]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(h[:2]))
	case 127:
		if _, err = io.ReadFull(c.r, h[:8]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(h[:8])
	}
	if !control && n > uint64(limit) {
		return false, 0, nil, errors.New("websocket message too large")
	}
	var mask [4]byte
	if _, err = io.ReadFull(c.r, mask[:]); err != nil {
		return
	}
	data = make([]byte, n)
	if _, err = io.ReadFull(c.r, data); err != nil {
		return
	}
	for i := range data {
		data[i] ^= mask[i&3]
	}
	return
}

// Write sends one message.
func (c *Conn) Write(kind int, msg []byte) error { return c.write(kind, msg) }

func (c *Conn) write(op int, p []byte) error {
	b := make([]byte, 0, len(p)+10)
	b = append(b, 0x80|byte(op))
	switch {
	case len(p) < 126:
		b = append(b, byte(len(p)))
	case len(p) < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 126), uint16(len(p)))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 127), uint64(len(p)))
	}
	b = append(b, p...)
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.c.SetWriteDeadline(time.Now().Add(20 * time.Second))
	_, err := c.c.Write(b)
	return err
}

// Close ends the connection.
func (c *Conn) Close() error { return c.c.Close() }
