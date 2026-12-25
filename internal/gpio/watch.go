package gpio

import (
	"maps"
	"os"
	"syscall"
	"time"
)

// Looking at a pin fifty times a second keeps a small board from ever resting,
// so the kernel is asked to report changes instead. In case it takes the
// request but never reports anything, someone still glances at the pins: now
// and then once a report has come in, every second until then, and as often as
// it takes to catch a button if the kernel turns out to miss changes.

// watcher is someone who wants to know when pins change.
type watcher struct {
	pins map[int]bool
	late time.Duration // how long after a change is soon enough
	told func()
}

// What is known about the kernel's reports.
const (
	untried = iota
	works
	silent
)

const (
	// Quick is soon enough to catch the push of a button.
	Quick = 20 * time.Millisecond

	hectic = 200 // changes in a second that no person makes
)

// Watch calls told whenever one of these pins may have changed: its level, or
// what it is used for. late is how long that can take if the kernel is no
// help. It replaces what this watcher asked for before. told can't wait for
// anything or ask about a pin itself; it is only a nudge.
func (h *Header) Watch(name string, pins []int, late time.Duration, told func()) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	w := watcher{pins: map[int]bool{}, late: late, told: told}
	for _, p := range pins {
		w.pins[p] = true
	}
	if old, ok := h.watchers[name]; ok && maps.Equal(old.pins, w.pins) {
		return
	}
	if h.watchers == nil {
		h.watchers = map[string]watcher{}
	}
	h.watchers[name] = w
	h.listen()
	h.glanceNow()
}

// watched reports whether anyone waits for this pin, and how soon they need to
// hear.
func (h *Header) watched(bcm int) (late time.Duration, ok bool) {
	for _, w := range h.watchers {
		if w.pins[bcm] && (!ok || w.late < late) {
			late, ok = w.late, true
		}
	}
	return late, ok
}

// tell passes a change on.
func (h *Header) tell(bcm int) {
	for _, w := range h.watchers {
		if w.pins[bcm] {
			w.told()
		}
	}
}

// listen has the kernel report on the inputs that are watched, and only those.
func (h *Header) listen() {
	any := false
	for bcm, c := range h.held {
		if c.cfg.Mode != "in" {
			continue
		}
		if _, ok := h.watched(bcm); !ok {
			c.deafen()
			continue
		}
		any = true
		if c.events != nil || time.Now().Before(c.loud) || h.edges == silent {
			continue
		}
		c.last, _ = getValue(c.fd)
		if configure(c.fd, inputFlags(c.cfg.Pull)|flagRising|flagFalling) != nil {
			h.edges = silent
			continue
		}
		fd, err := syscall.Dup(c.fd)
		if err != nil {
			continue
		}
		syscall.CloseOnExec(fd)
		_ = syscall.SetNonblock(fd, true)
		c.events = os.NewFile(uintptr(fd), "pin")
		go h.hear(bcm, c, c.events)
	}
	switch {
	case any && h.glancing == nil:
		h.glancing = make(chan struct{})
		go h.glance(h.glancing)
	case !any && h.glancing != nil:
		close(h.glancing)
		h.glancing = nil
	}
}

func configure(fd int, flags uint64) error {
	b := make([]byte, 272)
	le.PutUint64(b, flags)
	return ioctl(uintptr(fd), ioctlSetConfig, b)
}

// deafen stops the reports about an input.
func (c *held) deafen() {
	if c.events == nil {
		return
	}
	c.events.Close()
	c.events = nil
	_ = configure(c.fd, inputFlags(c.cfg.Pull))
}

// hear waits for the kernel's reports about one pin.
func (h *Header) hear(bcm int, c *held, events *os.File) {
	b := make([]byte, 16*48) // struct gpio_v2_line_event, as many as the kernel keeps
	began, first := time.Now(), uint32(0)
	for {
		n, err := events.Read(b)
		if err != nil || n < 48 {
			return
		}
		seq := le.Uint32(b[n-48+20:]) // counts every change, also the ones that didn't fit
		h.mu.Lock()
		h.edges = works
		h.reports++
		c.last, _ = getValue(c.fd)
		h.tell(bcm)
		if since := time.Since(began); since > time.Second {
			if first > 0 && float64(seq-first) > hectic*since.Seconds() && c.events == events {
				// A loose wire, or something that isn't a button. Each report
				// takes time, so go back to glancing for a while.
				c.loud = time.Now().Add(time.Minute)
				c.deafen()
				h.glanceNow()
			}
			began, first = time.Now(), seq
		}
		h.mu.Unlock()
		time.Sleep(Quick)
	}
}

// glanceNow is for when what to look at, or how often, has changed.
func (h *Header) glanceNow() {
	select {
	case h.now <- struct{}{}:
	default:
	}
}

// glance looks at the watched inputs itself.
func (h *Header) glance(stop chan struct{}) {
	seen := 0
	for {
		h.mu.Lock()
		wait := time.Second
		if h.edges == works {
			wait = 30 * time.Second
		}
		for bcm, c := range h.held {
			late, ok := h.watched(bcm)
			if c.cfg.Mode != "in" || !ok {
				continue
			}
			if h.edges == silent || c.events == nil {
				wait = min(wait, late)
			}
			if high, err := getValue(c.fd); err == nil && high != c.last {
				c.last = high
				if h.edges == untried && h.reports == seen {
					h.edges = silent
				}
				h.tell(bcm)
			}
		}
		seen = h.reports
		h.listen() // a loud one may have settled
		h.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-stop:
			t.Stop()
			return
		case <-h.now:
			t.Stop()
		case <-t.C:
		}
	}
}
