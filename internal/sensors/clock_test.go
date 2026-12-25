package sensors

import (
	"testing"
	"time"
)

// memory is a chip that is a row of registers, like most of them.
type memory struct {
	r     [64]byte
	ticks int // the register that counts, or -1
	wrote int
}

func (m *memory) tx(w, r []byte) error {
	if m.ticks >= 0 && len(r) == 1 { // the test for ticking reads just one
		m.r[m.ticks] ^= 1
	}
	if len(w) > 1 {
		m.wrote++
		copy(m.r[w[0]:], w[1:])
	}
	if len(w) > 0 {
		for i := range r {
			r[i] = m.r[(int(w[0])+i)%len(m.r)]
		}
	}
	return nil
}

type fakeClock struct {
	trusted bool
	got     time.Time
}

func (f *fakeClock) Trusted() bool { return f.trusted }
func (f *fakeClock) FromModule(t time.Time) bool {
	f.got = t
	return true
}

func TestClockModules(t *testing.T) {
	tick = time.Millisecond
	fill := func(at int, b ...byte) (m memory) {
		copy(m.r[at:], b)
		m.ticks = at
		return m
	}
	ds := fill(0, 0x30, 0x59, 0x23, 5, 0x31, 0x12, 0x26)
	ds.r[14], ds.r[15], ds.r[17], ds.r[18] = 0x1c, 0x08, 21, 0x40
	empty := ds
	empty.r[15] = 0x88
	pcf := fill(3, 0x30, 0x59, 0x23, 0x31, 4, 0x12, 0x26)
	pcf.r[2] = 0xe0
	small := fill(2, 0x30, 0x59, 0x23, 0x31, 4, 0x12, 0x26)
	old := fill(0, 0x30, 0x59, 0x23, 5, 0x31, 0x12, 0x26, 0x03)
	fresh := fill(0, 0x80, 0, 0, 1, 1, 1, 0, 3)
	fresh.ticks = -1
	kitchen := fill(0, 0x30, 0x59, 0x40|0x20|0x11, 5, 0x31, 0x12, 0x26, 0x03) // 11:59:30 PM

	want := time.Date(2026, 12, 31, 23, 59, 30, 0, time.UTC)
	for _, c := range []struct {
		name string
		addr byte
		m    memory
		sure bool
	}{{"DS3231", 0x68, ds, true}, {"DS3231", 0x68, empty, false}, {"PCF8523", 0x68, pcf, true}, {"PCF8563", 0x51, small, true}, {"DS1307", 0x68, old, true}, {"DS1307", 0x68, fresh, false}, {"DS1307", 0x68, kitchen, true}} {
		chip := c.m
		b := fakeBus{c.addr: chip.tx}
		clock := &fakeClock{}
		p := &Poller{Clock: clock}
		p.findClockOn(b, map[byte]bool{})
		if p.module == nil || p.module.name != c.name {
			t.Errorf("%s: found %+v", c.name, p.module)
			continue
		}
		if chip.wrote > 0 {
			t.Errorf("%s: written to before it was needed", c.name)
		}
		chip.ticks = -1
		at := p.module.at
		chip.r[at] = chip.r[at]&0x80 | 0x30
		if c.name == "DS1307" && !c.sure {
			chip.r[at] = 0x80
		}
		p.keepTimeOn(b)
		if c.sure && !clock.got.Equal(want) || !c.sure && !clock.got.IsZero() {
			t.Errorf("%s: the board's clock was set to %v", c.name, clock.got)
		}
		clock.trusted = true // the internet says what time it is
		p.keepTimeOn(b)
		now, sure, err := p.module.get(b)
		if d := time.Since(now); err != nil || !sure || d < -2*time.Second || d > 2*time.Second {
			t.Errorf("%s: set to %v, %v, %v", c.name, now, sure, err)
		}
		if n := chip.wrote; n == 0 {
			t.Errorf("%s: wasn't set", c.name)
		} else if p.keepTimeOn(b); chip.wrote != n {
			t.Errorf("%s: set again for no reason", c.name)
		}
		if c.name == "PCF8523" && chip.r[2] != 0 {
			t.Errorf("%s: won't use its battery", c.name)
		}
	}

	// Others that live at the same address aren't taken for a clock.
	still := old
	still.ticks = -1
	motion := fill(0, 0x81, 0x7f, 0x05, 0xf1, 0x3c, 0x9e, 0x10)
	for name, m := range map[string]memory{"nothing": {ticks: -1}, "one that doesn't tick": still, "a motion sensor": motion} {
		p := &Poller{Clock: &fakeClock{}}
		p.findClockOn(fakeBus{0x68: m.tx, 0x51: m.tx}, map[byte]bool{})
		if p.module != nil {
			t.Errorf("%s was taken for a %s", name, p.module.name)
		}
	}
}
