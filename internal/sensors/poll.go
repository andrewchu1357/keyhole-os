package sensors

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"keyhole/internal/config"
)

const (
	every  = 10 * time.Second // how often to read
	rescan = 30 * time.Second // how often to look for new ones
)

// found is a sensor that is there.
type found struct {
	id, name, where string
	read            reader
	fails           int
	every           time.Duration
	next            time.Time
}

// Device describes a sensor for the page.
type Device struct {
	Name  string `json:"name"`
	Where string `json:"where"`
	Error string `json:"error,omitempty"`
}

// Poller reads the sensors on the pins.
type Poller struct {
	Store    *Store
	Overlays string // folder with the hardware descriptions
	Conf     func() config.Sensors
	Clock    Timekeeper // nil if the time isn't its business

	mu      sync.Mutex
	kick    chan struct{}
	devices []Device
	trouble map[string]string
	taken   map[int]string
	keeper  string

	module  *module // a clock with a battery
	lost    int
	bus     *i2cBus
	oneWire bool
	have    map[string]*found
	errs    map[string]string
	scanned time.Time
}

// Apply notices changed settings now.
func (p *Poller) Apply() {
	select {
	case p.wake() <- struct{}{}:
	default:
	}
}

func (p *Poller) wake() chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.kick == nil {
		p.kick = make(chan struct{}, 1)
	}
	return p.kick
}

// Devices lists the sensors that were found, and what is wrong with the rest.
func (p *Poller) Devices() ([]Device, map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := map[string]string{}
	for k, v := range p.trouble {
		t[k] = v
	}
	return append([]Device{}, p.devices...), t
}

// Taken says what a pin is being used for, or "".
func (p *Poller) Taken(pin int) string {
	c := p.Conf()
	for _, x := range c.Probes {
		if x.Pin == pin {
			return strings.ToUpper(x.Kind) + " sensor"
		}
	}
	switch {
	case c.I2C && (pin == 2 || pin == 3):
		return "I2C sensors"
	case c.OneWire && pin == 4:
		return "1-Wire sensors"
	}
	return ""
}

// Run reads the sensors until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	kick := p.wake()
	p.have, p.errs, p.trouble = map[string]*found{}, map[string]string{}, map[string]string{}
	for {
		c := p.Conf()
		p.connect(&c)
		if time.Since(p.scanned) > rescan {
			p.scanned = time.Now()
			p.scan(&c)
		}
		p.keepTime()
		p.read(ctx)
		wait := every
		if !c.I2C && !c.OneWire && len(c.Probes) == 0 && len(p.have) == 0 { // until one is switched on
			wait = time.Hour
		}
		select {
		case <-ctx.Done():
			return
		case <-kick:
			p.scanned = time.Time{}
		case <-time.After(wait):
		}
	}
}

func (p *Poller) say(what, why string) {
	p.mu.Lock()
	was := p.trouble[what]
	if why == "" {
		delete(p.trouble, what)
	} else {
		p.trouble[what] = why
	}
	p.mu.Unlock()
	if why != "" && was != why {
		log.Printf("sensors: %s: %s", what, why)
	}
}

// connect switches the pins over to what the settings ask for.
func (p *Poller) connect(c *config.Sensors) {
	const dev = "/dev/i2c-1"
	switch {
	case c.I2C && p.bus == nil:
		if _, err := os.Stat("/sys/class/i2c-adapter/i2c-1"); err != nil {
			if err := addOverlay("i2c1", filepath.Join(p.Overlays, "i2c1.dtbo")); err != nil {
				p.say("i2c", "I2C couldn't be switched on. "+err.Error())
				return
			}
		}
		quiet("modprobe", "i2c-dev")
		waitFor(dev)
		b, err := openI2C(dev)
		if err != nil {
			p.say("i2c", "I2C couldn't be switched on. Something else may be using GPIO 2 or 3.")
			dropOverlay("i2c1")
			return
		}
		_ = os.Chown(dev, 0, 987) // so programs can use it too
		_ = os.Chmod(dev, 0o660)
		p.bus, p.scanned = b, time.Time{}
		p.say("i2c", "")
	case !c.I2C && p.bus != nil:
		p.bus.Close()
		p.bus = nil
		dropOverlay("i2c1")
		p.forget("i2c-")
		p.say("i2c", "")
	case !c.I2C && hasOverlay("i2c1"): // left by a previous run
		dropOverlay("i2c1")
	}
	switch {
	case c.OneWire && !p.oneWire:
		quiet("modprobe", "-a", "w1-gpio", "w1_therm")
		if m, _ := filepath.Glob("/sys/bus/w1/devices/w1_bus_master*"); len(m) == 0 {
			if err := addOverlay("w1", filepath.Join(p.Overlays, "w1.dtbo")); err != nil {
				p.say("1wire", "1-Wire couldn't be switched on. "+err.Error())
				return
			}
			if !waitFor("/sys/bus/w1/devices/w1_bus_master*") {
				p.say("1wire", "1-Wire couldn't be switched on. Something else may be using GPIO 4.")
				dropOverlay("w1")
				return
			}
		}
		p.oneWire, p.scanned = true, time.Time{}
		p.say("1wire", "")
	case !c.OneWire && (p.oneWire || hasOverlay("w1")):
		p.oneWire = false
		dropOverlay("w1")
		p.forget("w1-")
		p.say("1wire", "")
	}
}

func (p *Poller) forget(prefix string) {
	for id := range p.have {
		if strings.HasPrefix(id, prefix) {
			delete(p.have, id)
			delete(p.errs, id)
		}
	}
}

// scan looks for sensors that weren't there before.
func (p *Poller) scan(c *config.Sensors) {
	stuck := ""
	if p.bus != nil {
		stuck = wires(p.bus)
		p.say("i2c", stuck)
	}
	if p.bus != nil && stuck == "" {
		used := map[byte]bool{}
		for _, f := range p.have {
			if a, err := strconv.ParseUint(strings.TrimPrefix(f.id, "i2c-"), 16, 8); err == nil && strings.HasPrefix(f.id, "i2c-") {
				used[byte(a)] = true
			}
		}
		p.findClockOn(p.bus, used)
		for _, chip := range chips {
			for _, a := range chip.addrs {
				if used[a] {
					continue
				}
				if r := chip.open(p.bus, a); r != nil {
					used[a] = true
					f := &found{id: fmt.Sprintf("i2c-%02x", a), name: chip.name, where: fmt.Sprintf("I2C, address 0x%02x", a), read: r}
					p.have[f.id] = f
					log.Printf("sensors: found %s at 0x%02x", chip.name, a)
				}
			}
		}
	}
	if p.oneWire {
		dirs, _ := filepath.Glob("/sys/bus/w1/devices/*-*")
		for _, d := range dirs {
			n := filepath.Base(d)
			if !slices.Contains([]string{"10", "22", "28", "3b", "42"}, strings.ToLower(n[:2])) || p.have["w1-"+n] != nil {
				continue
			}
			f := d
			p.have["w1-"+n] = &found{id: "w1-" + n, name: "DS18B20", where: "1-Wire, " + n, read: func() ([]sample, error) { return readW1(f) }}
			log.Printf("sensors: found a DS18B20 (%s)", n)
		}
	}
	want := map[string]bool{}
	for _, x := range c.Probes {
		id := fmt.Sprintf("%s-%d", x.Kind, x.Pin)
		want[id] = true
		if p.have[id] == nil {
			p.have[id] = &found{id: id, name: strings.ToUpper(x.Kind), where: fmt.Sprintf("GPIO %d", x.Pin), every: 30 * time.Second, read: func() ([]sample, error) { return readDHT(x) }}
		}
	}
	for id := range p.have {
		if strings.HasPrefix(id, "dht") && !want[id] {
			delete(p.have, id)
			delete(p.errs, id)
		}
	}
}

func readW1(dir string) ([]sample, error) {
	b, err := os.ReadFile(filepath.Join(dir, "temperature"))
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, errQuiet
	}
	if n == 85000 { // what it says before it has measured anything
		return nil, errCRC
	}
	return []sample{temp(float64(n) / 1000)}, nil
}

func (p *Poller) read(ctx context.Context) {
	c := p.Conf()
	now := time.Now()
	for id, f := range p.have {
		if ctx.Err() != nil {
			return
		}
		if now.Before(f.next) {
			continue
		}
		f.next = now.Add(max(f.every, every) - time.Second)
		s, err := f.read()
		if err != nil {
			f.fails++
			if f.fails == 3 {
				p.errs[id] = friendly(err)
				log.Printf("sensors: %s (%s): %v", f.name, f.where, err)
			}
			if f.fails > 12 && !strings.HasPrefix(id, "dht") { // unplugged: look for it afresh
				delete(p.have, id)
				delete(p.errs, id)
			}
			continue
		}
		f.fails = 0
		delete(p.errs, id)
		for _, x := range s {
			r := describe(f, x)
			if n := c.Names[r.ID]; n != "" {
				r.Name = n
			}
			if err := p.Store.Add(r); err != nil {
				p.errs[id] = err.Error()
			}
		}
	}
	var list []Device
	for id, f := range p.have {
		list = append(list, Device{Name: f.name, Where: f.where, Error: p.errs[id]})
	}
	keeper := ""
	if p.module != nil {
		keeper = p.module.name
		list = append(list, Device{Name: keeper + " clock", Where: p.module.where()})
	}
	slices.SortFunc(list, func(a, b Device) int { return strings.Compare(a.Where, b.Where) })
	p.mu.Lock()
	p.devices, p.keeper = list, keeper
	p.mu.Unlock()
}

func friendly(err error) string {
	switch err {
	case errQuiet:
		return "It isn't answering. Check its wires."
	case errWarming:
		return "It is still warming up."
	case errCRC:
		return "Its answers are garbled. Check its wires, and keep them short."
	}
	return "It stopped answering. Check its wires."
}

func describe(f *found, s sample) Reading {
	r := Reading{ID: f.id + "-" + s.kind, Unit: s.unit, Kind: s.kind, Value: s.value, Source: f.name + ", " + f.where}
	r.Name = strings.ToUpper(s.kind[:1]) + s.kind[1:]
	if s.kind == "co2" {
		r.Name = "CO2"
	}
	if s.label != "" {
		r.ID, r.Name = f.id+"-"+strings.ToLower(s.label), r.Name+" "+s.label
	}
	return r
}
