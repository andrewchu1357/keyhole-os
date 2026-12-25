package netmgr

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// ctrl talks to hostapd and wpa_supplicant over their control sockets.
type ctrl struct {
	c     *net.UnixConn
	local string
}

var ctrlSeq atomic.Uint32

func openCtrl(remote string) (*ctrl, error) {
	local := filepath.Join(runDir, fmt.Sprintf("ctrl-%d", ctrlSeq.Add(1)))
	os.Remove(local)
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: remote, Net: "unixgram"})
	if err != nil {
		os.Remove(local)
		return nil, err
	}
	return &ctrl{c: c, local: local}, nil
}

func (c *ctrl) close() {
	c.c.Close()
	os.Remove(c.local)
}

func (c *ctrl) ask(cmd string) (string, error) {
	c.c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.c.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 8192)
	for {
		n, err := c.c.Read(buf)
		if err != nil {
			return "", err
		}
		if n > 0 && buf[0] == '<' { // an event, not our reply
			continue
		}
		return strings.TrimSpace(string(buf[:n])), nil
	}
}

// askOnce opens a socket for a single question.
func askOnce(remote, cmd string) (string, error) {
	c, err := openCtrl(remote)
	if err != nil {
		return "", err
	}
	defer c.close()
	return c.ask(cmd)
}

// fields parses the key=value lines STATUS returns.
func fields(s string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

// follow delivers events such as CTRL-EVENT-CONNECTED until the socket closes.
func follow(remote string) (<-chan string, func(), error) {
	c, err := openCtrl(remote)
	if err != nil {
		return nil, nil, err
	}
	if r, err := c.ask("ATTACH"); err != nil || r != "OK" {
		c.close()
		return nil, nil, errors.Join(err, fmt.Errorf("attach: %q", r))
	}
	c.c.SetDeadline(time.Time{})
	ch := make(chan string, 64)
	go func() {
		defer close(ch)
		buf := make([]byte, 4096)
		for {
			n, err := c.c.Read(buf)
			if err != nil {
				return
			}
			s := string(buf[:n])
			if i := strings.IndexByte(s, '>'); strings.HasPrefix(s, "<") && i > 0 {
				s = s[i+1:]
			}
			select {
			case ch <- strings.TrimSpace(s):
			default:
			}
		}
	}()
	return ch, c.close, nil
}
