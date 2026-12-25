package netmgr

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// runDir holds sockets, generated configs and leases. It lives in RAM.
const runDir = "/run/keyhole"

// run executes a short command and returns its output.
func run(name string, args ...string) (string, error) {
	return runIn("", 15*time.Second, name, args...)
}

func runIn(stdin string, limit time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	b, err := cmd.CombinedOutput()
	out := strings.TrimSpace(string(b))
	if err != nil {
		first, _, _ := strings.Cut(out, "\n")
		return out, fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, first)
	}
	return out, nil
}

// quiet runs a command whose failure doesn't matter.
func quiet(name string, args ...string) { _, _ = run(name, args...) }

// proc is a helper program Keyhole keeps running.
type proc struct {
	name string
	cmd  *exec.Cmd
	done chan struct{}
}

// start runs one. The manager hears about it when it ends or says something
// that matters.
func (m *Manager) start(name string, args ...string) (*proc, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	w := &lineLog{prefix: filepath.Base(name), heard: func(line string) {
		if matters(line) {
			m.stir()
		}
	}}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{name: filepath.Base(name), cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		if err != nil {
			log.Printf("%s stopped: %v", p.name, err)
		}
		close(p.done)
		m.stir()
	}()
	return p, nil
}

func (p *proc) running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *proc) stop() {
	if !p.running() {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(4 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

// Harmless complaints: hostapd says this one at every start, because the
// kernel has no VLAN support and Keyhole doesn't use any.
const pointless = "vlan_set_name_type"

// lineLog passes a program's output to the log, skipping immediate repeats.
type lineLog struct {
	prefix string
	heard  func(line string)
	buf    []byte
	last   string
	count  int
}

func (l *lineLog) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			if len(l.buf) > 4096 {
				l.buf = nil
			}
			return len(p), nil
		}
		line := strings.TrimSpace(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
		if line == "" || strings.Contains(line, pointless) {
			continue
		}
		if l.heard != nil {
			l.heard(line)
		}
		if line == l.last {
			l.count++
			continue
		}
		if l.count > 0 {
			log.Printf("%s: (last line repeated %d times)", l.prefix, l.count)
		}
		l.last, l.count = line, 0
		log.Printf("%s: %s", l.prefix, line)
	}
}

func writeSecret(name, content string) (string, error) {
	p := filepath.Join(runDir, name)
	return p, os.WriteFile(p, []byte(content), 0o600)
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}
