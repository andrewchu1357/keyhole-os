package helper

import (
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func wait(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 100 {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s never happened", what)
}

func TestKeepsRunning(t *testing.T) {
	PidDir = t.TempDir()
	var mu sync.Mutex
	var said []string
	h := &Helper{Name: "bell"}
	c := Cmd{Path: "/bin/sh", Args: []string{"-c", "echo up; sleep 0.1; echo falling over >&2; exit 3"}, Line: func(l string) {
		mu.Lock()
		said = append(said, l)
		mu.Unlock()
	}}
	h.Keep(c)
	wait(t, "a second start", func() bool { mu.Lock(); defer mu.Unlock(); return strings.Count(strings.Join(said, ","), "up") >= 2 })
	if _, _, _, note := h.State(); !strings.Contains(note, "falling over") {
		t.Errorf("it doesn't say why it stopped: %q", note)
	}
	h.Stop()
	mu.Lock()
	n := len(said)
	mu.Unlock()
	time.Sleep(2500 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(said) != n {
		t.Error("it started again after it was stopped")
	}
}

func TestStopsEverythingItStarted(t *testing.T) {
	PidDir = t.TempDir()
	mark := t.TempDir() + "/pid"
	h := &Helper{Name: "nest"}
	h.Keep(Cmd{Path: "/bin/sh", Args: []string{"-c", "sleep 300 & echo $! > " + mark + "; wait"}})
	var pid int
	wait(t, "the start", func() bool {
		b, _ := os.ReadFile(mark)
		for _, c := range strings.TrimSpace(string(b)) {
			pid = pid*10 + int(c-'0')
		}
		return pid > 0
	})
	h.Stop()
	wait(t, "the end of what it had started", func() bool { return syscall.Kill(pid, 0) != nil })
}

func TestSameSettingsLeaveItAlone(t *testing.T) {
	PidDir = t.TempDir()
	h := &Helper{Name: "calm"}
	c := Cmd{Path: "/bin/sleep", Args: []string{"300"}}
	h.Keep(c)
	_, on, since, _ := h.State()
	h.Keep(c)
	if _, _, again, _ := h.State(); !on || !again.Equal(since) {
		t.Error("it was restarted for nothing")
	}
	c.Args = []string{"301"}
	h.Keep(c)
	if _, _, again, _ := h.State(); again.Equal(since) {
		t.Error("it kept its old settings")
	}
	h.Stop()
}

func TestCleanup(t *testing.T) {
	PidDir = t.TempDir()
	h := &Helper{Name: "left"}
	h.Keep(Cmd{Path: "/bin/sleep", Args: []string{"300"}})
	cmd := h.cmd
	h.mu.Lock()
	h.want = nil // as if this Keyhole had died: nobody starts it again
	h.mu.Unlock()
	Cleanup()
	wait(t, "the end of a leftover", func() bool { return syscall.Kill(cmd.Process.Pid, 0) != nil })
}

func TestListening(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue
   0: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 5123
   1: 0100007F:1F90 0100007F:C350 01 00000000:00000000 00:00000000 00000000     0        0 5124`
	if !listening(table, 22) || listening(table, 8080) || listening(table, 2) || listening("", 22) {
		t.Error("the table is read wrong")
	}
}
