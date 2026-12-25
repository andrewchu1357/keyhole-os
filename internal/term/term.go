// Package term runs shells for the web page. A shell carries on when the page
// goes away, because Wi-Fi drops and phones go to sleep, and shows what was
// missed when somebody comes back to it.
package term

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"keyhole/internal/ws"
)

const (
	maxOpen = 4         // each one costs memory
	history = 128 << 10 // output kept for coming back to
)

func ioctl(f *os.File, req uintptr, p unsafe.Pointer) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var e syscall.Errno
	if err := rc.Control(func(fd uintptr) { _, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(p)) }); err != nil {
		return err
	}
	if e != 0 {
		return e
	}
	return nil
}

func openPTY() (master, slave *os.File, err error) {
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("ptmx: %w", err)
	}
	master = os.NewFile(uintptr(fd), "ptmx") // non-blocking, so Close interrupts Read
	var unlock, n int32
	if err = ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err == nil {
		err = ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&n))
	}
	if err == nil {
		slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

type size struct{ rows, cols, x, y uint16 }

// Questions programs ask the terminal, such as "where is the cursor?". When old
// output is shown again they must go, or the browser would answer them a second
// time and the answers would be typed into the shell.
var queries = regexp.MustCompile(`\x1b\[(\?|>|=)?[0-9;]*[cn]|\x1b\][0-9;]+;\?(\x07|\x1b\\)|\x1bP[^\x1b]*\x1b\\|\x05`)

// Set is every open terminal.
type Set struct {
	Dir string
	Env func() []string

	mu   sync.Mutex
	list []*session
	last int
}

type session struct {
	id    int
	since time.Time
	m     *os.File
	pid   int

	mu   sync.Mutex // guards conn and past, and keeps output in order
	conn *ws.Conn
	past []byte
	over bool
}

// Info describes a terminal for the page.
type Info struct {
	ID    int    `json:"id"`
	Doing string `json:"doing"` // the program in front, or "" at the prompt
	Open  bool   `json:"open"`  // somebody is looking at it
	Since int64  `json:"since"` // seconds
}

// List returns the open terminals, oldest first.
func (t *Set) List() []Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []Info{}
	for _, s := range t.list {
		s.mu.Lock()
		out = append(out, Info{s.id, s.doing(), s.conn != nil, int64(time.Since(s.since).Seconds())})
		s.mu.Unlock()
	}
	return out
}

func (s *session) doing() string {
	var front int32
	if ioctl(s.m, syscall.TIOCGPGRP, unsafe.Pointer(&front)) != nil || int(front) == s.pid || front <= 0 {
		return ""
	}
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(int(front)) + "/comm")
	return strings.TrimSpace(string(b))
}

// Close ends one terminal and whatever is running in it.
func (t *Set) Close(id int) {
	t.mu.Lock()
	i := slices.IndexFunc(t.list, func(s *session) bool { return s.id == id })
	var s *session
	if i >= 0 {
		s = t.list[i]
	}
	t.mu.Unlock()
	if s != nil {
		s.hangUp()
	}
}

// LetGo disconnects every browser, leaving the shells running.
func (t *Set) LetGo() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.list {
		s.mu.Lock()
		if s.conn != nil {
			s.conn.Close()
			s.conn = nil
		}
		s.mu.Unlock()
	}
}

func end(c *ws.Conn, why string) {
	b, _ := json.Marshal(map[string]string{"end": why})
	_ = c.Write(ws.Text, b)
	c.Close()
}

// Serve connects a browser to terminal id, or to a new one when id is 0. It
// returns when the browser goes away. Binary messages are keystrokes and
// output; text messages are control.
func (t *Set) Serve(c *ws.Conn, id int) error {
	defer c.Close()
	t.mu.Lock()
	var s *session
	if i := slices.IndexFunc(t.list, func(s *session) bool { return s.id == id }); i >= 0 {
		s = t.list[i]
	}
	if s == nil {
		if id != 0 {
			t.mu.Unlock()
			end(c, "That terminal has ended.")
			return nil
		}
		if len(t.list) >= maxOpen {
			t.mu.Unlock()
			end(c, "Four terminals are open, which is the most Keyhole allows. Close one first.")
			return nil
		}
		var err error
		if s, err = t.start(); err != nil {
			t.mu.Unlock()
			end(c, "The terminal couldn't be opened.")
			return err
		}
	}
	t.mu.Unlock()

	s.mu.Lock()
	if s.conn != nil { // one viewer at a time; the newest wins
		go end(s.conn, "This terminal was opened somewhere else.")
	}
	s.conn = c
	err := c.Write(ws.Text, fmt.Appendf(nil, `{"id":%d}`, s.id))
	if err == nil && len(s.past) > 0 {
		err = c.Write(ws.Binary, queries.ReplaceAll(s.past, nil))
	}
	over := s.over
	s.mu.Unlock()
	if over {
		end(c, "The session ended.")
		return nil
	}

	first := true
	for err == nil {
		var kind int
		var msg []byte
		if kind, msg, err = c.Read(); err != nil {
			break
		}
		if kind == ws.Binary {
			_ = s.m.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := s.m.Write(msg); err != nil {
				break
			}
			continue
		}
		var ctl struct{ Rows, Cols uint16 }
		if json.Unmarshal(msg, &ctl) == nil && ctl.Rows > 0 && ctl.Cols > 0 {
			sz := size{rows: min(ctl.Rows, 500), cols: min(ctl.Cols, 500)}
			if first && len(s.past) > 0 { // makes full-screen programs draw themselves again
				odd := size{rows: sz.rows, cols: sz.cols + 1}
				_ = ioctl(s.m, syscall.TIOCSWINSZ, unsafe.Pointer(&odd))
			}
			first = false
			_ = ioctl(s.m, syscall.TIOCSWINSZ, unsafe.Pointer(&sz))
		}
	}
	s.mu.Lock()
	if s.conn == c {
		s.conn = nil
	}
	s.mu.Unlock()
	return nil
}

// start opens a shell. The caller holds t.mu.
func (t *Set) start() (*session, error) {
	m, tty, err := openPTY()
	if err != nil {
		return nil, err
	}
	defer tty.Close()
	cmd := exec.Command("/bin/sh", "-l")
	cmd.Dir, cmd.Env = t.Dir, t.Env()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		m.Close()
		return nil, err
	}
	t.last++
	s := &session{id: t.last, since: time.Now(), m: m, pid: cmd.Process.Pid}
	t.list = append(t.list, s)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 16<<10)
		for {
			n, err := m.Read(buf)
			if n > 0 {
				s.output(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		select { // its last words; something left in the background can hold the line open
		case <-drained:
		case <-time.After(300 * time.Millisecond):
		}
		s.hangUp()
		m.Close()
		t.mu.Lock()
		t.list = slices.DeleteFunc(t.list, func(x *session) bool { return x == s })
		t.mu.Unlock()
		s.mu.Lock()
		s.over = true
		if s.conn != nil {
			end(s.conn, "The session ended.")
			s.conn = nil
		}
		s.mu.Unlock()
	}()
	return s, nil
}

func (s *session) output(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.past = append(s.past, b...)
	if len(s.past) > history*3/2 {
		cut := s.past[len(s.past)-history:]
		if i := bytes.IndexByte(cut, '\n'); i >= 0 {
			cut = cut[i+1:]
		}
		s.past = append(make([]byte, 0, history*3/2+16<<10), cut...)
	}
	if s.conn != nil && s.conn.Write(ws.Binary, b) != nil {
		s.conn.Close()
		s.conn = nil
	}
}

// hangUp ends everything in the terminal, politely at first.
func (s *session) hangUp() {
	var front int32
	_ = ioctl(s.m, syscall.TIOCGPGRP, unsafe.Pointer(&front))
	all := []int{s.pid}
	if front > 1 && int(front) != s.pid {
		all = append(all, int(front))
	}
	for _, p := range all {
		_ = syscall.Kill(-p, syscall.SIGHUP)
	}
	go func() {
		time.Sleep(3 * time.Second)
		s.mu.Lock()
		over := s.over
		s.mu.Unlock()
		if !over {
			for _, p := range all {
				_ = syscall.Kill(-p, syscall.SIGKILL)
			}
		}
	}()
}
