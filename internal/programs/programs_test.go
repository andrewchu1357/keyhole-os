package programs

import (
	"strings"
	"testing"
	"time"

	"keyhole/internal/config"
)

func wait(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("never happened:", what)
}

func TestLifecycle(t *testing.T) {
	s := &Set{Dir: t.TempDir(), Name: func() string { return "Test" }}
	list := []config.Program{
		{ID: "loop", Name: "loop", Command: "echo hi $KEYHOLE_NAME; sleep 60 & sleep 60", Autostart: true},
		{ID: "once", Name: "once", Command: "echo done"},
		{ID: "bad", Name: "bad", Command: "exit 3", Autostart: true},
	}
	s.Load(list, true)
	st := func(i int) State { return s.List(list)[i] }
	text := func(id string) string { l, _ := s.Log(id); return l }
	wait(t, "autostart", func() bool { return st(0).Running && strings.Contains(text("loop"), "hi Test") })
	if st(1).Running || st(1).Starts != 0 {
		t.Error("started something that wasn't asked for")
	}
	wait(t, "restart after a crash", func() bool { return st(2).Starts >= 2 })
	if !strings.Contains(text("bad"), "exit status 3") {
		t.Error(text("bad"))
	}
	s.Start("once")
	wait(t, "one-off finishes", func() bool { return st(1).Starts == 1 && !st(1).Running })
	time.Sleep(300 * time.Millisecond)
	if st(1).Starts != 1 {
		t.Error("a finished one-off was started again")
	}
	s.Stop("loop")
	if st(0).Running {
		t.Error("still running")
	}
	list[0].Command = "echo changed; sleep 60"
	s.Load(list, false)
	if st(0).Running {
		t.Error("editing a stopped program started it")
	}
	s.Start("loop")
	wait(t, "new command", func() bool { return strings.Contains(text("loop"), "changed") })
	s.Load(list[1:], false)
	if s.Start("loop") == nil {
		t.Error("removed program still there")
	}
	s.Close()
}

func TestRing(t *testing.T) {
	var r ring
	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 5000; i++ {
		r.Write([]byte(line))
	}
	if n := len(r.String()); n > logSize*3/2 || n < logSize/2 || !strings.HasPrefix(r.String(), "xxx") {
		t.Error(n)
	}
	r.Write([]byte("partial"))
	r.note("Stopped.")
	if r.tail() != "partial" {
		t.Errorf("last line is %q", r.tail())
	}
	if !strings.HasSuffix(r.String(), "partial\n— Stopped.\n") {
		t.Error(r.String()[len(r.String())-40:])
	}
}

func TestCheck(t *testing.T) {
	for _, p := range []config.Program{{}, {Name: "x"}, {Command: "x"}, {Name: "x", Command: "a\x00"}} {
		if Check(&p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
}
