package sensors

import (
	"fmt"
	"log"
	"time"
)

// Clock modules are chips with a battery that keep the time while the board is
// off. A Pi has nothing like that, and one that is never online has no other
// way to know what time it is after a power cut.

// Timekeeper is the board's own clock.
type Timekeeper interface {
	Trusted() bool             // set from the internet or by the owner's phone
	FromModule(time.Time) bool // reports if it moved
}

type module struct {
	name string
	addr byte
	at   byte // the register with the seconds; the rest of the time follows
	nxp  bool // the day comes before the day of the week
}

var modules = []module{{"DS3231", 0x68, 0, false}, {"PCF8523", 0x68, 3, true}, {"DS1307", 0x68, 0, false}, {"PCF8563", 0x51, 2, true}}

func bcd(b byte) int   { return int(b>>4)*10 + int(b&15) }
func toBCD(n int) byte { return byte(n/10<<4 | n%10) }

// when reads a time from its seven registers. It is false when they can't be
// a time at all, which is how other chips at the same address are told apart.
func (m module) when(d []byte) (time.Time, bool) {
	day, week := d[4], d[3]
	first := 1 // Sunday, or whatever its maker likes
	if m.nxp {
		day, week, first = d[3], d[4], 0
	}
	hour := bcd(d[2])
	switch {
	case d[2]&0x80 != 0, m.nxp && d[2]&0x40 != 0:
		return time.Time{}, false
	case d[2]&0x40 != 0: // someone set it to count like a kitchen clock
		if hour = bcd(d[2] & 0x1f); hour < 1 || hour > 12 {
			return time.Time{}, false
		}
		if hour %= 12; d[2]&0x20 != 0 {
			hour += 12
		}
	}
	for _, b := range []byte{d[0] & 0x7f, d[1], day, d[5] & 0x1f, d[6]} {
		if b&15 > 9 || b>>4 > 9 {
			return time.Time{}, false
		}
	}
	sec, min, mon := bcd(d[0]&0x7f), bcd(d[1]), bcd(d[5]&0x1f)
	if sec > 59 || min > 59 || hour > 23 || d[5]&0x60 != 0 || mon < 1 || mon > 12 || day&0xc0 != 0 || bcd(day) < 1 || bcd(day) > 31 || int(week) < first || int(week) > first+6 {
		return time.Time{}, false
	}
	return time.Date(2000+bcd(d[6]), time.Month(mon), bcd(day), hour, min, sec, 0, time.UTC), true
}

// look checks for this chip. It only ever reads, since something else may
// live at that address.
func (m module) look(b bus) bool {
	d, err := reg(b, m.addr, 0, 8)
	if err != nil {
		return false
	}
	if m.at > 0 || m.name == "DS3231" {
		if d, err = reg(b, m.addr, 0, 20); err != nil {
			return false
		}
	}
	if _, ok := m.when(d[m.at:]); !ok {
		return false
	}
	switch m.name { // bits that are always 0
	case "DS3231":
		if d[0]&0x80 != 0 || d[14] == 0 || d[15]&0x70 != 0 || d[18]&0x3f != 0 || int8(d[17]) < -40 || int8(d[17]) > 85 {
			return false
		}
	case "PCF8523":
		if d[16]&0xf8 != 0 || d[18]&0xf8 != 0 {
			return false
		}
	case "DS1307":
		if d[7]&0x4c != 0 {
			return false
		}
		if string(d[:7]) == "\x80\x00\x00\x01\x01\x01\x00" { // brand new, and waiting to be started
			return true
		}
	case "PCF8563":
		if d[0]&0x57 != 0 || d[1]&0xe0 != 0 {
			return false
		}
	}
	time.Sleep(tick)
	e, err := reg(b, m.addr, m.at, 1)
	return err == nil && e[0] != d[m.at] // only a clock ticks
}

// tick is a little over a second.
var tick = 1100 * time.Millisecond

// get reads the time. It is false when the chip itself doesn't trust it,
// because its battery has been empty.
func (m module) get(b bus) (t time.Time, sure bool, err error) {
	d, err := reg(b, m.addr, m.at, 7)
	if err != nil {
		return t, false, err
	}
	t, ok := m.when(d)
	sure = ok && d[0]&0x80 == 0 && t.Year() >= 2026
	switch m.name {
	case "DS3231":
		s, err := reg(b, m.addr, 15, 1)
		sure = sure && err == nil && s[0]&0x80 == 0
	case "DS1307": // on its successor, the DS1338
		s, err := reg(b, m.addr, 7, 1)
		sure = sure && err == nil && s[0]&0x20 == 0
	}
	return t, sure, nil
}

// set writes the time, just as a second starts.
func (m module) set(b bus, now func() time.Time) error {
	if m.name == "PCF8523" { // or it won't switch over to its battery
		if err := b.Tx(m.addr, []byte{2, 0}, nil); err != nil {
			return err
		}
	}
	t := now()
	time.Sleep(t.Truncate(time.Second).Add(time.Second).Sub(t))
	t = now().UTC().Round(time.Second)
	day, week := toBCD(t.Day()), byte(t.Weekday())
	third, fourth := week+1, day
	if m.nxp {
		third, fourth = day, week
	}
	if err := b.Tx(m.addr, []byte{m.at, toBCD(t.Second()), toBCD(t.Minute()), toBCD(t.Hour()), third, fourth, toBCD(int(t.Month())), toBCD(t.Year() % 100)}, nil); err != nil {
		return err
	}
	switch m.name { // it can be trusted again
	case "DS3231":
		s, err := reg(b, m.addr, 15, 1)
		if err != nil {
			return err
		}
		return b.Tx(m.addr, []byte{15, s[0] &^ 0x80}, nil)
	case "DS1307":
		s, err := reg(b, m.addr, 7, 1)
		if err != nil {
			return err
		}
		return b.Tx(m.addr, []byte{7, s[0] &^ 0x20}, nil)
	}
	return nil
}

// keepTime looks after the clock module, if there is one: the board's clock is
// set from it at start-up, and it is set once the right time is known.
func (p *Poller) keepTime() {
	if p.bus == nil {
		p.module = nil
		return
	}
	p.keepTimeOn(p.bus)
}

func (p *Poller) keepTimeOn(b bus) {
	if p.module == nil {
		return
	}
	m := *p.module
	t, sure, err := m.get(b)
	if err != nil {
		if p.lost++; p.lost > 12 {
			p.module = nil
		}
		return
	}
	p.lost = 0
	off := time.Until(t)
	switch {
	case p.Clock.Trusted():
		if !sure || off > 2*time.Second || off < -3*time.Second {
			if err := m.set(b, time.Now); err != nil {
				log.Printf("clock: the %s can't be set: %v", m.name, err)
			} else {
				log.Printf("clock: the %s has been set", m.name)
			}
		}
	case sure:
		if p.Clock.FromModule(t) {
			log.Printf("clock: set from the %s", m.name)
		}
	}
}

// findClockOn looks for a clock module.
func (p *Poller) findClockOn(b bus, used map[byte]bool) {
	if p.Clock == nil {
		return
	}
	if p.module != nil {
		used[p.module.addr] = true
		return
	}
	for _, m := range modules {
		if !used[m.addr] && m.look(b) {
			log.Printf("clock: found a %s at 0x%02x", m.name, m.addr)
			p.module, p.lost, used[m.addr] = &m, 0, true
		}
	}
}

func (m module) where() string { return fmt.Sprintf("I2C, address 0x%02x", m.addr) }

// ClockModule names the chip that keeps the time while the board is off, or "".
func (p *Poller) ClockModule() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keeper
}
