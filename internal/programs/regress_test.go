package programs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"keyhole/internal/config"
)

func TestFinishedIsFinished(t *testing.T) {
	s := &Set{Dir: t.TempDir(), Name: func() string { return "x" }}
	l := []config.Program{{ID: "a", Name: "a", Command: "true", Autostart: true}, {ID: "b", Name: "b", Command: "exit 1"}}
	s.Load(l, true)
	s.Start("b")
	time.Sleep(3500 * time.Millisecond)
	for _, p := range s.List(l) {
		if p.Starts != 1 {
			t.Errorf("%s: started %d times: %s", p.ID, p.Starts, p.Note)
		}
	}
	s.Close()
}

func TestStopIsPolite(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "x.sh"), []byte("trap 'sleep 1; echo saved > saved; exit' TERM\nwhile :; do sleep 0.1; done\n"), 0o644)
	s := &Set{Dir: d, Name: func() string { return "x" }}
	s.Load([]config.Program{{ID: "a", Name: "a", Command: "sh x.sh >/dev/null 2>&1; true"}}, false)
	s.Start("a")
	time.Sleep(500 * time.Millisecond)
	s.Stop("a")
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(d, "saved")); err != nil {
		t.Error("it was killed before it could save")
	}
}

func TestNoOverlap(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "x.sh"), []byte("mkdir lock || { echo clash >> clash; exit 1; }\ntrap 'sleep 1; rmdir lock; exit' TERM\nwhile :; do sleep 0.1; done\n"), 0o644)
	s := &Set{Dir: d, Name: func() string { return "x" }}
	s.Load([]config.Program{{ID: "a", Name: "a", Command: "exec sh x.sh", Autostart: true}}, true)
	time.Sleep(500 * time.Millisecond)
	s.Load([]config.Program{{ID: "a", Name: "a", Command: "exec  sh x.sh", Autostart: true}}, false)
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(d, "clash")); err == nil {
		t.Error("the new copy started while the old one was still finishing")
	}
	s.Close()
}

func TestTimes(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	s := &Set{Dir: t.TempDir(), Name: func() string { return "x" }, Zone: func() (*time.Location, string) { return loc, "EST5EDT,M3.2.0,M11.1.0" }}
	l := []config.Program{
		{ID: "d", Name: "d", Command: "date +%Z", When: "times", At: "07:30", Days: []int{1, 5}},
		{ID: "e", Name: "e", Command: "true", When: "times", Every: 10},
	}
	s.Load(l, true)
	starts := func(i int) int { time.Sleep(150 * time.Millisecond); return s.List(l)[i].Starts }
	fri := time.Date(2027, 1, 1, 7, 29, 59, 0, loc)
	s.tick(time.Date(1970, 1, 2, 7, 30, 0, 0, loc)) // a Friday, but the clock isn't set
	s.tick(fri)
	if starts(0) != 0 {
		t.Error("too early")
	}
	for i := 1; i < 50; i += 7 {
		s.tick(fri.Add(time.Duration(i) * time.Second))
	}
	if n := starts(0); n != 1 {
		t.Error("started", n, "times")
	}
	if out, _ := s.Log("d"); out[:3] != "EST" && out[:3] != "EDT" {
		t.Error("program doesn't know the zone:", out)
	}
	s.tick(fri.AddDate(0, 0, 1).Add(time.Second)) // Saturday
	if starts(0) != 1 {
		t.Error("ran on the wrong day")
	}
	s.mu.Lock()
	next, _ := s.next(s.m["d"], fri.Add(time.Hour))
	s.m["e"].base = time.Now()
	s.m["e"].starts = 0
	s.mu.Unlock()
	if got := fri.Add(time.Hour).Add(time.Duration(next) * time.Second); got.Weekday() != time.Monday || got.Format("15:04") != "07:29" && got.Format("15:04") != "07:30" {
		t.Error("next run is", got)
	}
	s.tick(time.Now().Add(9 * time.Minute))
	if starts(1) != 0 {
		t.Error("interval too short")
	}
	s.tick(time.Now().Add(10*time.Minute + time.Second))
	s.tick(time.Now().Add(10*time.Minute + 2*time.Second))
	if n := starts(1); n != 1 {
		t.Error("interval ran", n, "times")
	}
	s.Close()
}

func TestPin(t *testing.T) {
	high, used := true, true
	s := &Set{Dir: t.TempDir(), Name: func() string { return "x" }, Pin: func(n int) (bool, bool) { return high, used }}
	l := []config.Program{{ID: "p", Name: "p", Command: "true", When: "pin", Pin: 17, Edge: "low"}}
	s.Load(l, true)
	now := time.Now()
	seq := func(levels ...bool) int {
		for _, high = range levels {
			now = now.Add(bounce)
			s.look(now)
		}
		time.Sleep(150 * time.Millisecond)
		return s.List(l)[0].Starts
	}
	if seq(false, false, false) != 0 {
		t.Error("ran because of how the pin already was")
	}
	if seq(true, true, false, true, false, true, true) != 0 {
		t.Error("ran because of a bounce")
	}
	if seq(false, false, false, false) != 1 {
		t.Error("missed a press")
	}
	if seq(true, true, false, false) != 2 {
		t.Error("missed the second press")
	}
	used = false
	s.look(now)
	if s.List(l)[0].Problem == "" {
		t.Error("doesn't say the pin is unusable")
	}
	used = true
	if seq(false, false) != 2 {
		t.Error("ran when the pin came back")
	}
	s.Close()
}

func TestWhenIsChecked(t *testing.T) {
	bad := []config.Program{{When: "times"}, {When: "times", At: "7:30"}, {When: "times", At: "25:00"}, {When: "pin", Pin: 1, Edge: "high"}, {When: "pin", Pin: 4}, {When: "sometimes"}, {When: "times", Every: 99999}}
	for _, p := range bad {
		p.Name, p.Command = "x", "x"
		if Check(&p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	p := config.Program{Name: "x", Command: "x", When: "times", At: "07:30", Days: []int{5, 1, 1, 9}, Pin: 4, Autostart: true}
	if err := Check(&p); err != nil || len(p.Days) != 2 || p.Pin != 0 || p.Autostart {
		t.Errorf("%v %+v", err, p)
	}
	old := config.Program{Name: "x", Command: "x", Autostart: true}
	if Check(&old); old.When != "always" {
		t.Error("programs from 0.1 should keep starting")
	}
}

func TestReadingTrigger(t *testing.T) {
	dir := t.TempDir()
	v, ok := 20.0, true
	s := &Set{Dir: dir, Name: func() string { return "x" }, Reading: func(string) (float64, bool) { return v, ok }}
	defer s.Close()
	p := config.Program{ID: "ab", Name: "fan", Command: "echo $KEYHOLE_READING >> out", When: "reading", Reading: "shed", Edge: "above", Limit: 25}
	if err := Check(&p); err != nil || p.Limit != 25 || p.Reading != "shed" {
		t.Fatal(err, p)
	}
	for _, bad := range []config.Program{{Name: "a", Command: "b", When: "reading", Edge: "above"}, {Name: "a", Command: "b", When: "reading", Reading: "x", Edge: "high"}} {
		if Check(&bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	s.Load([]config.Program{p}, true)
	now := time.Now()
	step := func(value float64, later time.Duration) {
		v, now = value, now.Add(later)
		s.check(now)
	}
	runs := func() string {
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if st := s.List([]config.Program{p}); !st[0].Running && !st[0].Stopping {
				break
			}
		}
		b, _ := os.ReadFile(filepath.Join(dir, "out"))
		return strings.Join(strings.Fields(string(b)), " ")
	}
	step(20, 0)
	if got := runs(); got != "" {
		t.Error("ran too early:", got)
	}
	step(26, time.Second)
	step(27, time.Second)
	if got := runs(); got != "26" {
		t.Errorf("after passing the limit: %q", got)
	}
	for i := 0; i < 20; i++ { // hovering
		step(24.9, 5*time.Second)
		step(25.1, 5*time.Second)
	}
	if got := runs(); got != "26" {
		t.Errorf("hovering set it off again: %q", got)
	}
	ok = false // the sensor drops out for a moment
	step(0, 10*time.Minute)
	if st := s.List([]config.Program{p}); st[0].Problem == "" {
		t.Error("doesn't say that the sensor is gone")
	}
	ok = true
	step(26, time.Second)
	if got := runs(); got != "26" {
		t.Errorf("coming back set it off: %q", got)
	}
	step(20, time.Second)
	step(20, 2*time.Minute)
	step(30.5, time.Second)
	if got := runs(); got != "26 30.5" {
		t.Errorf("second time: %q", got)
	}
}
