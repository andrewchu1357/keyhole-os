//go:build dev

package sensors

import (
	"math"
	"time"
)

// Pretend fills in a made-up month around a value, for development.
func (s *Store) Pretend(id string, middle, swing float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*series{}
	}
	x := newSeries(Reading{ID: id})
	now := time.Now()
	for m := monthLen * 60; m > 0; m-- {
		t := now.Add(-time.Duration(m) * time.Minute)
		if m > 300 && m < 340 { // a gap, as if it had been unplugged
			continue
		}
		if m > dayLen && m%10 != 0 {
			continue
		}
		h := float64(t.Unix()) / 3600
		x.add(middle+swing*(0.7*math.Sin(h/24*2*math.Pi)+0.3*math.Sin(h/3.1)+0.05*math.Sin(h*40)), t)
	}
	s.m[id] = x
}
