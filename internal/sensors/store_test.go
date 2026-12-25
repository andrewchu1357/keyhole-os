package sensors

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSeries(t *testing.T) {
	s := newSeries(Reading{ID: "a"})
	t0 := time.Unix(1_798_000_000-1_798_000_000%3600, 0)
	s.add(10, t0)
	s.add(20, t0.Add(30*time.Second))
	s.add(30, t0.Add(3*time.Minute))
	at := func(d time.Duration) float32 { return s.day[t0.Add(d).Unix()/60%dayLen] }
	if at(0) != 15 || at(time.Minute) == at(time.Minute) || at(3*time.Minute) != 30 {
		t.Error(at(0), at(time.Minute), at(3*time.Minute))
	}
	h := s.month[t0.Unix()/3600%monthLen]
	if h.Min != 10 || h.Mean != 20 || h.Max != 30 {
		t.Errorf("%+v", h)
	}
	s.add(5, t0.Add(-20*time.Second)) // a clock corrected by a little keeps its history
	if at(0) != 15 || at(3*time.Minute) != 17.5 {
		t.Error("a small correction broke it:", at(0), at(3*time.Minute))
	}
	s.add(7, t0.Add(400*24*time.Hour)) // the clock was wrong before
	n := 0
	for _, v := range s.day {
		if v == v {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d minutes left after the clock jumped", n)
	}
}

func TestStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "readings")
	s := &Store{Path: p}
	heard := 0
	s.Hear(func(r Reading) { heard++ })
	if err := s.Add(Reading{ID: "shed", Name: "Shed", Unit: "°C", Value: 21.5}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Reading{{ID: "x", Value: math.NaN()}, {ID: "x", Value: math.Inf(1)}, {Value: 1}, {ID: "x", Unit: "much too long a unit", Value: 1}} {
		if s.Add(bad) == nil {
			t.Errorf("took %+v", bad)
		}
	}
	if heard != 1 {
		t.Errorf("heard %d", heard)
	}
	if v, ok := s.Value("shed"); !ok || v != 21.5 {
		t.Error(v, ok)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	u := &Store{Path: p}
	if err := u.Load(); err != nil {
		t.Fatal(err)
	}
	l := u.List()
	if len(l) != 1 || l[0].Name != "Shed" || !l[0].Old || l[0].Value != 21.5 {
		t.Fatalf("%+v", l)
	}
	if _, ok := u.Value("shed"); ok {
		t.Error("a value from before a restart set something off")
	}
	d, _ := u.Day("shed")
	if d[len(d)-1] == nil && d[len(d)-2] == nil {
		t.Error("the day was lost")
	}
	m, _ := u.Month("shed")
	if m[len(m)-1] == nil && m[len(m)-2] == nil {
		t.Error("the month was lost")
	}
	b, _ := os.ReadFile(p)
	os.WriteFile(p, b[:len(b)/2], 0o600)
	if (&Store{Path: p}).Load() == nil {
		t.Error("took half a file")
	}
	for i := range 60 {
		s.Add(Reading{ID: string(rune('A' + i)), Value: 1})
	}
	if n := len(s.List()); n != Most {
		t.Errorf("%d readings", n)
	}
	s.Forget("shed")
	if _, ok := s.Day("shed"); ok {
		t.Error("not forgotten")
	}
}
