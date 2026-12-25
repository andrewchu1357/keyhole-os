// Package sensors reads what is wired to the pins, and remembers readings for
// the page to draw. Programs can add readings of their own.
package sensors

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"keyhole/internal/config"
)

const (
	dayLen   = 24 * 60 // minutes
	monthLen = 31 * 24 // hours
	// Most is how many different readings are remembered, about 15 KB each.
	Most  = 40
	magic = "KHREAD1\n"
)

var nan = float32(math.NaN())

// Reading is one thing being measured, and its latest value.
type Reading struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Unit   string  `json:"unit"`
	Kind   string  `json:"kind"`   // temperature, humidity, pressure, light, voltage or ""
	Source string  `json:"source"` // where it comes from, in words
	Value  float64 `json:"value"`
	At     int64   `json:"at"`  // seconds since 1970
	Old    bool    `json:"old"` // nothing new has come in for a while
	Hidden bool    `json:"hidden"`
}

type hour struct{ Min, Mean, Max float32 }

type series struct {
	r    Reading
	seen time.Time // by the clock that never jumps

	day   [dayLen]float32 // by minute since 1970, modulo the length
	last  int64           // the newest minute in it
	sum   float64         // of the minute being filled
	n     int
	month [monthLen]hour
	hour  int64 // the newest hour in it
	hsum  float64
	hn    int
}

func newSeries(r Reading) *series {
	s := &series{r: r}
	s.clearDay()
	s.clearMonth()
	return s
}

func (s *series) clearDay() {
	for i := range s.day {
		s.day[i] = nan
	}
	s.last, s.sum, s.n = 0, 0, 0
}

func (s *series) clearMonth() {
	for i := range s.month {
		s.month[i] = hour{nan, nan, nan}
	}
	s.hour, s.hsum, s.hn = 0, 0, 0
}

func (s *series) add(v float64, now time.Time) {
	m, h := now.Unix()/60, now.Unix()/3600
	switch d := m - s.last; {
	case s.last == 0 || d >= dayLen || d < -15: // the clock was set
		s.clearDay()
		s.last = m
	case d > 0:
		for i := s.last + 1; i <= m; i++ {
			s.day[i%dayLen] = nan
		}
		s.last, s.sum, s.n = m, 0, 0
	}
	s.sum += v
	s.n++
	s.day[s.last%dayLen] = float32(s.sum / float64(s.n))

	switch d := h - s.hour; {
	case s.hour == 0 || d >= monthLen || d < -1:
		s.clearMonth()
		s.hour = h
	case d > 0:
		for i := s.hour + 1; i <= h; i++ {
			s.month[i%monthLen] = hour{nan, nan, nan}
		}
		s.hour, s.hsum, s.hn = h, 0, 0
	}
	x := &s.month[s.hour%monthLen]
	if s.hn == 0 && x.Mean == x.Mean { // carried over from before a restart
		s.hsum, s.hn = float64(x.Mean), 1
	}
	s.hsum += v
	s.hn++
	x.Mean = float32(s.hsum / float64(s.hn))
	if f := float32(v); x.Min != x.Min || f < x.Min {
		x.Min = f
	}
	if f := float32(v); x.Max != x.Max || f > x.Max {
		x.Max = f
	}
}

// Store remembers readings.
type Store struct {
	Path string // saved here now and then

	mu    sync.Mutex
	m     map[string]*series
	dirty bool
	heard []func(Reading)
}

// Hear calls f for each new value, in turn. Set it up before adding any.
func (s *Store) Hear(f func(Reading)) { s.heard = append(s.heard, f) }

// Slug makes an id out of a name.
func Slug(name string) string {
	if strings.IndexFunc(name, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' }) < 0 {
		return ""
	}
	return config.Slug(name)
}

// ErrFull is returned when there is no room for another reading.
var ErrFull = config.ErrInvalid("That's as many different readings as Keyhole can keep. Forget one on the Sensors page first.")

// Add records a value. r needs an ID; the rest describes it.
func (s *Store) Add(r Reading) error {
	if math.IsNaN(r.Value) || math.IsInf(r.Value, 0) || math.Abs(r.Value) > 1e30 {
		return config.ErrInvalid("That isn't a number Keyhole can record.")
	}
	if r.ID == "" || len(r.Name) > 60 || len(r.Unit) > 12 {
		return config.ErrInvalid("A reading needs a name of up to 60 letters, and a unit of up to 12.")
	}
	now := time.Now()
	r.At = now.Unix()
	s.mu.Lock()
	if s.m == nil {
		s.m = map[string]*series{}
	}
	x := s.m[r.ID]
	if x == nil {
		if len(s.m) >= Most {
			s.mu.Unlock()
			return ErrFull
		}
		x = newSeries(r)
		s.m[r.ID] = x
	}
	if x.r.Unit != r.Unit && r.Unit != "" && x.r.Unit != "" { // Celsius to Fahrenheit, say: old values mean nothing now
		x.clearDay()
		x.clearMonth()
	}
	if r.Unit == "" {
		r.Unit = x.r.Unit
	}
	x.r, x.seen = r, now
	x.add(r.Value, now)
	s.dirty = true
	s.mu.Unlock()
	for _, f := range s.heard {
		f(r)
	}
	return nil
}

// What people look for first comes first.
var order = map[string]int{"temperature": -3, "humidity": -2, "pressure": -1}

// List returns the latest of everything, one sensor after another.
func (s *Store) List() []Reading {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Reading, 0, len(s.m))
	for _, x := range s.m {
		r := x.r
		r.Old = x.seen.IsZero() || time.Since(x.seen) > 10*time.Minute
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Reading) int {
		return cmp.Or(strings.Compare(a.Source, b.Source), order[a.Kind]-order[b.Kind], strings.Compare(a.ID, b.ID))
	})
	return out
}

// Value is the latest value of a reading, if it is recent.
func (s *Store) Value(id string) (v float64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.m[id]
	if x == nil || x.seen.IsZero() || time.Since(x.seen) > 10*time.Minute {
		return 0, false
	}
	return x.r.Value, true
}

// Forget drops a reading and its history.
func (s *Store) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
	s.dirty = true
}

// Day returns the last 24 hours, one value a minute, ending now. Missing
// minutes are null.
func (s *Store) Day(id string) ([]*float32, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.m[id]
	if x == nil {
		return nil, false
	}
	out := make([]*float32, dayLen)
	now := time.Now().Unix() / 60
	for i := range out {
		m := now - int64(dayLen-1-i)
		if m > x.last || m <= x.last-dayLen {
			continue
		}
		if v := x.day[m%dayLen]; v == v {
			out[i] = &v
		}
	}
	return out, true
}

// Quarters returns the last day of everything in means of 15 minutes, for
// small charts.
func (s *Store) Quarters() map[string][]*float32 {
	s.mu.Lock()
	ids := make([]string, 0, len(s.m))
	for id := range s.m {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	out := map[string][]*float32{}
	for _, id := range ids {
		day, ok := s.Day(id)
		if !ok {
			continue
		}
		q := make([]*float32, 0, len(day)/15)
		for ; len(day) >= 15; day = day[15:] {
			var sum float32
			n := 0
			for _, v := range day[:15] {
				if v != nil {
					sum += *v
					n++
				}
			}
			if n == 0 {
				q = append(q, nil)
				continue
			}
			sum /= float32(n)
			q = append(q, &sum)
		}
		out[id] = q
	}
	return out
}

// Month returns the last 31 days, one row an hour: lowest, mean, highest.
func (s *Store) Month(id string) ([]*[3]float32, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.m[id]
	if x == nil {
		return nil, false
	}
	out := make([]*[3]float32, monthLen)
	now := time.Now().Unix() / 3600
	for i := range out {
		h := now - int64(monthLen-1-i)
		if h > x.hour || h <= x.hour-monthLen {
			continue
		}
		if v := x.month[h%monthLen]; v.Mean == v.Mean {
			out[i] = &[3]float32{v.Min, v.Mean, v.Max}
		}
	}
	return out, true
}

// Save writes everything to the card if anything has changed.
func (s *Store) Save() error {
	s.mu.Lock()
	if !s.dirty || s.Path == "" {
		s.mu.Unlock()
		return nil
	}
	out := []byte(magic)
	put := func(v any) { out, _ = binary.Append(out, binary.LittleEndian, v) }
	for _, x := range s.m {
		head, err := json.Marshal(x.r)
		if err != nil {
			continue
		}
		put(uint32(len(head)))
		out = append(out, head...)
		put(x.last)
		put(x.day[:])
		put(x.hour)
		put(x.month[:])
	}
	s.dirty = false
	s.mu.Unlock()
	return config.WriteFile(s.Path, out, 0o600)
}

// Load brings back what Save wrote.
func (s *Store) Load() error {
	f, err := os.Open(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	head := make([]byte, len(magic))
	if _, err := io.ReadFull(r, head); err != nil || string(head) != magic {
		return errors.New("the saved readings are damaged")
	}
	m := map[string]*series{}
	for len(m) < Most {
		var n uint32
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			break
		}
		if n > 4096 {
			return errors.New("the saved readings are damaged")
		}
		b := make([]byte, n)
		var x series
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		if err := json.Unmarshal(b, &x.r); err != nil || x.r.ID == "" {
			return errors.New("the saved readings are damaged")
		}
		for _, v := range []any{&x.last, x.day[:], &x.hour, x.month[:]} {
			if err := binary.Read(r, binary.LittleEndian, v); err != nil {
				return err
			}
		}
		m[x.r.ID] = &x
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*series{}
	}
	for id, x := range m {
		if s.m[id] == nil {
			s.m[id] = x
		}
	}
	return nil
}
