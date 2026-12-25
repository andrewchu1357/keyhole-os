// Package helper keeps other people's servers running next to Keyhole: the
// SSH server, Tailscale and the apps.
package helper

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// PidDir remembers what is running, so that a new Keyhole can clear up after
// one that died.
var PidDir = "/run/keyhole/helpers"

// Cleanup ends everything left over from an earlier run.
func Cleanup() {
	files, _ := filepath.Glob(PidDir + "/*")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		os.Remove(f)
	}
	os.MkdirAll(PidDir, 0o755)
}

// Cmd describes what to run.
type Cmd struct {
	Path  string
	Args  []string
	Env   []string
	Dir   string
	Cred  *syscall.Credential // nil runs it as root
	Score int                 // how readily the kernel ends it when memory runs out
	Line  func(string)        // gets each line it prints; nil sends them to the log
}

func (c *Cmd) same(o *Cmd) bool {
	key := func(c *Cmd) string {
		return fmt.Sprint(c.Path, "\x00", strings.Join(c.Args, "\x00"), "\x00\x00", strings.Join(c.Env, "\x00"), c.Dir)
	}
	return key(c) == key(o)
}

// Helper keeps one server running, starting it again if it stops.
type Helper struct {
	Name string

	mu    sync.Mutex
	want  *Cmd
	cmd   *exec.Cmd
	since time.Time
	fails int
	note  string
	timer *time.Timer
	ended chan struct{}
}

// State says how it is doing. note explains the last time it stopped.
func (h *Helper) State() (wanted, running bool, since time.Time, note string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.want != nil, h.cmd != nil, h.since, h.note
}

// Keep starts it, or restarts it when what to run has changed.
func (h *Helper) Keep(c Cmd) {
	h.mu.Lock()
	if h.want != nil && h.want.same(&c) {
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	h.Stop()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.want, h.fails, h.note = &c, 0, ""
	h.start()
}

// Restart makes it read its settings again.
func (h *Helper) Restart() {
	h.mu.Lock()
	c := h.want
	h.mu.Unlock()
	if c == nil {
		return
	}
	h.Stop()
	h.Keep(*c)
}

// Stop ends it, politely at first, and waits until it has gone.
func (h *Helper) Stop() {
	h.mu.Lock()
	h.want, h.note = nil, ""
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	cmd, ended := h.cmd, h.ended
	h.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-ended:
	case <-time.After(6 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-ended
	}
}

func (h *Helper) start() { // with h.mu held
	c := h.want
	// The kernel's choice of what to end first is inherited, and Keyhole itself
	// is near the bottom of that list.
	args := append([]string{"-c", `echo "$0" >/proc/self/oom_score_adj 2>/dev/null; exec "$@"`, strconv.Itoa(c.Score), c.Path}, c.Args...)
	cmd := exec.Command("/bin/sh", args...)
	cmd.Dir = c.Dir
	cmd.Env = append([]string{"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C.UTF-8", "HOME=/root"}, c.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: c.Cred}
	line := c.Line
	if line == nil {
		line = func(s string) { log.Printf("%s: %s", h.Name, s) }
	}
	out := &lines{to: line}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 2 * time.Second
	h.since = time.Now()
	if err := cmd.Start(); err != nil {
		h.note = "Couldn't start: " + err.Error()
		log.Printf("%s: %v", h.Name, err)
		h.again()
		return
	}
	pid := cmd.Process.Pid
	pidFile := filepath.Join(PidDir, h.Name)
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(pid)), 0o644)
	ended := make(chan struct{})
	h.cmd, h.ended = cmd, ended
	go func() {
		err := cmd.Wait()
		_ = syscall.Kill(-pid, syscall.SIGKILL) // anything it left behind
		out.flush()
		h.mu.Lock()
		defer h.mu.Unlock()
		defer close(ended)
		os.Remove(pidFile)
		h.cmd = nil
		ran := time.Since(h.since)
		h.since = time.Now()
		if h.want == nil {
			return
		}
		h.note = "Stopped by itself."
		if err != nil {
			h.note = "Stopped with an error (" + err.Error() + ")."
		}
		if last := out.last; last != "" {
			h.note += " It said: " + last
		}
		log.Printf("%s: stopped (%v)", h.Name, err)
		if ran > time.Minute {
			h.fails = 0
		}
		h.again()
	}()
}

func (h *Helper) again() { // with h.mu held
	h.fails++
	d := time.Duration(1<<min(h.fails, 6)) * time.Second
	h.timer = time.AfterFunc(d, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.timer = nil
		if h.want != nil && h.cmd == nil {
			h.start()
		}
	})
}

// lines cuts output into lines, dropping immediate repeats and floods.
type lines struct {
	to    func(string)
	buf   []byte
	last  string
	mu    sync.Mutex
	begin time.Time
	n     int
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			if len(l.buf) > 4096 {
				l.buf = l.buf[:0]
			}
			return len(p), nil
		}
		l.say(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
	}
}

func (l *lines) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.say(string(l.buf))
	l.buf = nil
}

func (l *lines) say(s string) {
	s = strings.TrimSpace(strings.ToValidUTF8(s, "?"))
	if s == "" || s == l.last {
		return
	}
	l.last = s
	if time.Since(l.begin) > time.Minute {
		l.begin, l.n = time.Now(), 0
	}
	if l.n++; l.n <= 60 { // a minute
		l.to(s)
	}
}
