package programs

import (
	"context"
	"log"
	"slices"
	"strconv"
	"time"
)

// Programs can be started by the clock, a pin or a sensor instead of by hand.
// If one is still running when its moment comes, that moment is skipped.

func (s *Set) zone() (*time.Location, string) {
	if s.Zone == nil {
		return time.UTC, ""
	}
	return s.Zone()
}

// Without a battery the clock starts out years behind. Times of day mean
// nothing until it has been set once.
func clockSet(t time.Time) bool { return t.Year() >= 2026 }

// bounce is how long a pin has to stay at a level for it to count. A button
// makes and breaks contact a few times before it settles.
const bounce = 20 * time.Millisecond

func (s *Set) wake() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nudge == nil {
		s.nudge = make(chan struct{}, 1)
	}
	return s.nudge
}

// Look has Watch see whether anything should start: a pin changed, a reading
// came in, or the clock was moved.
func (s *Set) Look() {
	select {
	case s.wake() <- struct{}{}:
	default:
	}
}

// Heard is Look for when a reading comes in, which is often.
func (s *Set) Heard() {
	s.mu.Lock()
	any := false
	for _, r := range s.m {
		any = any || r.prog.When == "reading"
	}
	s.mu.Unlock()
	if any {
		s.Look()
	}
}

// Watch starts programs when their moment comes, until ctx ends. In between
// it sleeps for as long as nothing can happen.
func (s *Set) Watch(ctx context.Context) {
	nudge := s.wake()
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-nudge:
		case <-t.C:
		}
		now := time.Now()
		s.tick(now)
		s.check(now)
		if s.Pins != nil {
			s.Pins(s.pins())
		}
		s.look(time.Now())
		t.Reset(s.rest(time.Now()))
	}
}

// pins lists the ones that programs wait for.
func (s *Set) pins() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l []int
	for _, r := range s.m {
		if r.prog.When == "pin" {
			l = append(l, r.prog.Pin)
		}
	}
	return l
}

// rest says how long nothing will happen by itself.
func (s *Set) rest(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	wait := time.Hour
	for _, r := range s.m {
		p := &r.prog
		switch {
		case p.When == "times" && p.At == "":
			wait = min(wait, time.Duration(p.Every)*time.Minute-now.Sub(r.base))
		case p.When == "times": // every minute could be the one, as someone may move the clock
			wait = min(wait, now.Truncate(time.Minute).Add(time.Minute).Sub(now)+5*time.Millisecond)
		case p.When == "reading": // to notice when one stops coming in
			wait = min(wait, 30*time.Second)
		case p.When == "pin" && r.maybe != 0:
			wait = min(wait, bounce-now.Sub(r.since))
		}
	}
	return max(wait, time.Millisecond)
}

func (s *Set) fire(r *runner, why string) {
	if r.cmd != nil || r.ending != nil || s.closed {
		return
	}
	log.Printf("programs: %s: %q", why, r.prog.Name)
	r.fails = 0
	s.start(r)
}

// tick starts whatever is due.
func (s *Set) tick(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	loc, _ := s.zone()
	for _, r := range s.m {
		p := &r.prog
		switch {
		case p.When != "times":
		case p.At == "":
			// Counted on the steady clock, so setting the time doesn't matter.
			if every := time.Duration(p.Every) * time.Minute; now.Sub(r.base) >= every {
				if r.base = r.base.Add(every); now.Sub(r.base) >= every {
					r.base = now
				}
				s.fire(r, "time to run")
			}
		case clockSet(now):
			t := now.In(loc)
			minute := t.Format("2006-01-02 15:04")
			if t.Format("15:04") == p.At && r.fired != minute && onDay(p.Days, t) {
				r.fired = minute
				s.fire(r, "time to run")
			}
		}
	}
}

func onDay(days []int, t time.Time) bool {
	return len(days) == 0 || slices.Contains(days, int(t.Weekday()))
}

// look reads the pins being watched.
func (s *Set) look(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Pin == nil {
		return
	}
	for _, r := range s.m {
		if r.prog.When != "pin" {
			continue
		}
		high, ok := s.Pin(r.prog.Pin)
		if r.blind = !ok; !ok {
			r.level, r.maybe = 0, 0
			continue
		}
		at := 1
		if high {
			at = 2
		}
		switch {
		case at == r.level:
			r.maybe = 0
		case at != r.maybe:
			r.maybe, r.since = at, now
		case now.Sub(r.since) >= bounce:
			first := r.level == 0
			r.level, r.maybe = at, 0
			if !first && high == (r.prog.Edge == "high") {
				s.fire(r, "pin went "+r.prog.Edge)
			}
		}
	}
}

// settled is how long a reading has to be back on the other side before it
// can set a program off again, so one that hovers around the limit doesn't.
const settled = time.Minute

// check compares readings with the limits programs wait for. A reading that is
// already past its limit when Keyhole starts counts too: a fan that should be
// on has to come on.
func (s *Set) check(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Reading == nil {
		return
	}
	for _, r := range s.m {
		p := &r.prog
		if p.When != "reading" {
			continue
		}
		v, ok := s.Reading(p.Reading)
		if r.blind = !ok; !ok {
			continue // what it was doing before still counts
		}
		past := v > p.Limit
		if p.Edge == "below" {
			past = v < p.Limit
		}
		switch {
		case !past && r.level != 1:
			if r.level == 0 || r.back.IsZero() {
				r.back = now
			}
			if r.level == 0 || now.Sub(r.back) >= settled {
				r.level = 1
			}
		case past && r.level != 2:
			r.level, r.back = 2, time.Time{}
			r.value = strconv.FormatFloat(v, 'f', -1, 64)
			s.fire(r, "reading went "+p.Edge+" "+strconv.FormatFloat(p.Limit, 'f', -1, 64))
		case past:
			r.back = time.Time{}
		}
	}
}

// next says how long until a program runs by itself, and what is in the way.
func (s *Set) next(r *runner, now time.Time) (secs int64, problem string) {
	p := &r.prog
	switch {
	case p.When == "pin" && r.blind:
		return -1, "That pin isn't in use, so it can't be watched. Set it up under Pins."
	case p.When == "reading" && r.blind:
		return -1, "Nothing has come in from that sensor for a while, so it can't be watched."
	case p.When != "times":
		return -1, ""
	case p.At == "":
		return max(0, int64((time.Duration(p.Every)*time.Minute - now.Sub(r.base)).Seconds())), ""
	case !clockSet(now):
		return -1, "The clock hasn't been set yet. Keyhole sets it when it goes online, or when you sign in."
	}
	loc, _ := s.zone()
	t := now.In(loc)
	at, _ := time.Parse("15:04", p.At)
	for d := 0; d < 9; d++ {
		n := time.Date(t.Year(), t.Month(), t.Day()+d, at.Hour(), at.Minute(), 0, 0, loc)
		if n.After(now) && onDay(p.Days, n) {
			return int64(n.Sub(now).Seconds()), ""
		}
	}
	return -1, ""
}
