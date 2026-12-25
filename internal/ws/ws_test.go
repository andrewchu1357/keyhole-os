package ws

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// frame builds what a browser would send.
func frame(fin bool, op int, p []byte) []byte {
	b0 := byte(op)
	if fin {
		b0 |= 0x80
	}
	b := []byte{b0}
	switch {
	case len(p) < 126:
		b = append(b, 0x80|byte(len(p)))
	case len(p) < 1<<16:
		b = binary.BigEndian.AppendUint16(append(b, 0x80|126), uint16(len(p)))
	default:
		b = binary.BigEndian.AppendUint64(append(b, 0x80|127), uint64(len(p)))
	}
	mask := []byte{1, 2, 3, 4}
	b = append(b, mask...)
	for i, c := range p {
		b = append(b, c^mask[i&3])
	}
	return b
}

func pair(t *testing.T) (*Conn, net.Conn) {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	return &Conn{c: a, r: bufio.NewReader(a)}, b
}

func TestRead(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 70_000)
	c, far := pair(t)
	go func() {
		far.Write(frame(true, Binary, []byte("ls\n")))
		far.Write(frame(false, Text, []byte("he")))
		far.Write(frame(true, opPing, []byte("hi")))
		far.Write(frame(true, 0, []byte("llo")))
		far.Write(frame(true, Binary, big))
		far.Write(frame(true, opClose, []byte{3, 232}))
	}()
	got := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(far); got <- b }()

	if k, m, err := c.Read(); err != nil || k != Binary || string(m) != "ls\n" {
		t.Fatal(k, string(m), err)
	}
	if k, m, err := c.Read(); err != nil || k != Text || string(m) != "hello" {
		t.Fatal("fragments with a ping in between:", k, string(m), err)
	}
	if _, m, err := c.Read(); err != nil || !bytes.Equal(m, big) {
		t.Fatal("large message:", len(m), err)
	}
	if _, _, err := c.Read(); err != io.EOF {
		t.Fatal("close:", err)
	}
	c.Close()
	if b := <-got; !bytes.HasPrefix(b, []byte{0x80 | opPong, 2, 'h', 'i', 0x80 | opClose, 2, 3, 232}) {
		t.Errorf("replies: % x", b)
	}
}

func TestReadRefuses(t *testing.T) {
	huge := []byte{0x82, 0x80 | 127, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	for name, b := range map[string][]byte{
		"unmasked":         {0x82, 1, 'a'},
		"stray fragment":   frame(true, 0, []byte("a")),
		"reserved bits":    append([]byte{0xf2}, frame(true, Binary, []byte("a"))[1:]...),
		"unknown kind":     frame(true, 5, nil),
		"split ping":       frame(false, opPing, nil),
		"huge":             huge,
		"text not text":    frame(true, Text, []byte{0xff, 0xfe}),
		"message in a msg": append(frame(false, Text, []byte("a")), frame(true, Text, []byte("b"))...),
	} {
		c, far := pair(t)
		go far.Write(b)
		done := make(chan error, 1)
		go func() { _, _, err := c.Read(); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("accepted:", name)
			}
		case <-time.After(3 * time.Second):
			t.Error("hung:", name)
		}
	}
}

func TestWrite(t *testing.T) {
	for _, n := range []int{0, 125, 126, 65535, 65536} {
		c, far := pair(t)
		go c.Write(Binary, make([]byte, n))
		h := make([]byte, 10)
		io.ReadFull(far, h[:2])
		if h[0] != 0x82 || h[1]&0x80 != 0 {
			t.Fatalf("% x", h[:2])
		}
		size := int(h[1])
		switch size {
		case 126:
			io.ReadFull(far, h[:2])
			size = int(binary.BigEndian.Uint16(h))
		case 127:
			io.ReadFull(far, h[:8])
			size = int(binary.BigEndian.Uint64(h))
		}
		if size != n {
			t.Errorf("wrote %d as %d", n, size)
		}
	}
}

func TestUpgrade(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := Upgrade(w, r); err == nil {
			c.Close()
		}
	}))
	defer s.Close()
	if r, err := http.Get(s.URL); err != nil || r.StatusCode != 400 {
		t.Error("plain request:", r, err)
	}
	c, err := net.Dial("tcp", strings.TrimPrefix(s.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: keep-alive, Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	b, _ := io.ReadAll(c)
	// The key and answer are the example in RFC 6455.
	if !strings.HasPrefix(string(b), "HTTP/1.1 101 ") || !strings.Contains(string(b), "Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n") {
		t.Errorf("%q", b)
	}
}
