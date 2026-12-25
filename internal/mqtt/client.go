// Package mqtt sends readings to a broker, such as the one in Home Assistant,
// and lets it switch the pins. It speaks just enough of MQTT 3.1.1 for that.
package mqtt

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// Options say how to reach a broker.
type Options struct {
	Host           string
	Port           int // 8883 means encrypted
	User, Password string
	ID             string
	WillTopic      string // told to everyone, and kept, if the connection drops
	Will           string
}

type client struct {
	conn net.Conn
	r    *bufio.Reader
	mu   sync.Mutex
}

// Errors worth explaining to the owner.
var (
	errAuth     = errors.New("The broker didn't accept the user name or password.")
	errRefused  = errors.New("The broker turned the connection down.")
	errNoBroker = errors.New("Nothing answers there. Check the address, and that the broker is running.")
	errCert     = errors.New("The broker's certificate isn't one Keyhole trusts.")
	errProtocol = errors.New("What answers there isn't an MQTT broker.")
)

func str(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
}

func packet(kind byte, body []byte) []byte {
	out := []byte{kind}
	n := len(body)
	for {
		b := byte(n % 128)
		if n /= 128; n > 0 {
			out = append(out, b|128)
			continue
		}
		out = append(out, b)
		return append(out, body...)
	}
}

const keepAlive = 60 * time.Second

func dial(ctx context.Context, o Options) (*client, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	addr := net.JoinHostPort(o.Host, strconv.Itoa(o.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, errNoBroker
	}
	if o.Port == 8883 {
		t := tls.Client(conn, &tls.Config{ServerName: o.Host})
		if err := t.HandshakeContext(ctx); err != nil {
			conn.Close()
			var bad *tls.CertificateVerificationError
			var unknown x509.UnknownAuthorityError
			if errors.As(err, &bad) || errors.As(err, &unknown) {
				return nil, errCert
			}
			return nil, errProtocol
		}
		conn = t
	}
	c := &client{conn: conn, r: bufio.NewReader(conn)}
	flags := byte(2) // start afresh
	body := str(nil, "MQTT")
	if o.WillTopic != "" {
		flags |= 4 | 32
	}
	if o.User != "" {
		flags |= 128
		if o.Password != "" {
			flags |= 64
		}
	}
	body = append(body, 4, flags)
	body = binary.BigEndian.AppendUint16(body, uint16(keepAlive/time.Second))
	body = str(body, o.ID)
	if o.WillTopic != "" {
		body = str(str(body, o.WillTopic), o.Will)
	}
	if o.User != "" {
		body = str(body, o.User)
		if o.Password != "" {
			body = str(body, o.Password)
		}
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write(packet(0x10, body)); err != nil {
		conn.Close()
		return nil, errNoBroker
	}
	kind, d, err := c.read()
	if err != nil || kind != 0x20 || len(d) != 2 {
		conn.Close()
		return nil, errProtocol
	}
	switch d[1] {
	case 0:
	case 4, 5:
		conn.Close()
		return nil, errAuth
	default:
		conn.Close()
		return nil, errRefused
	}
	_ = conn.SetDeadline(time.Time{})
	return c, nil
}

func (c *client) read() (kind byte, body []byte, err error) {
	kind, err = c.r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, shift := 0, 0
	for {
		b, err := c.r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		n |= int(b&127) << shift
		if b < 128 {
			break
		}
		if shift += 7; shift > 21 {
			return 0, nil, errProtocol
		}
	}
	if n > 64<<10 {
		return 0, nil, errProtocol
	}
	body = make([]byte, n)
	_, err = io.ReadFull(c.r, body)
	return kind, body, err
}

func (c *client) send(p []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, err := c.conn.Write(p)
	return err
}

func (c *client) publish(topic, payload string, keep bool) error {
	kind := byte(0x30)
	if keep {
		kind |= 1
	}
	return c.send(packet(kind, append(str(nil, topic), payload...)))
}

func (c *client) subscribe(topic string) error {
	return c.send(packet(0x82, append(str([]byte{0, 1}, topic), 0)))
}

func (c *client) ping() error { return c.send([]byte{0xc0, 0}) }

func (c *client) bye() {
	_ = c.send([]byte{0xe0, 0})
	c.conn.Close()
}

// listen hands each incoming message to f until the connection ends.
func (c *client) listen(f func(topic, payload string)) error {
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(keepAlive * 3 / 2))
		kind, d, err := c.read()
		if err != nil {
			return err
		}
		if kind>>4 != 3 || len(d) < 2 {
			continue
		}
		n := 2 + int(binary.BigEndian.Uint16(d))
		if n > len(d) {
			return errProtocol
		}
		topic := string(d[2:n])
		if kind&6 != 0 { // carries a number, which only matters for replies we never owe
			n += 2
		}
		if n <= len(d) {
			f(topic, string(d[n:]))
		}
	}
}
