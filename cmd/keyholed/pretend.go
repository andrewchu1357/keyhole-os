//go:build dev

package main

import (
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"keyhole/internal/apps"
	"keyhole/internal/config"
	"keyhole/internal/gadget"
	"keyhole/internal/sensors"
	"keyhole/internal/tailnet"
)

// Stand-ins for the parts that need real hardware or a real network.

type fakeTailnet struct {
	store *config.Store
	mu    sync.Mutex
	since time.Time
	state string // forced by -tailnet
}

func (f *fakeTailnet) Glance() tailnet.Status { return f.Status() }

func (f *fakeTailnet) Status() tailnet.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.store.Get()
	if !c.Tailnet.On {
		return tailnet.Status{State: "off"}
	}
	switch d := time.Since(f.since); {
	case f.state == "trouble":
		return tailnet.Status{State: "trouble", Note: "The auth key wasn't accepted. Make a new one and try again."}
	case d < 3*time.Second:
		return tailnet.Status{State: "starting"}
	case f.state == "signin" || d < 7*time.Second && c.Tailnet.AuthKey == "" && f.state == "":
		return tailnet.Status{State: "signin", URL: "https://login.tailscale.com/a/1b2c3d4e5f60"}
	}
	s := tailnet.Status{State: "on", Host: "attic-pi.tail1a2b3.ts.net", Address: "100.88.14.7", Tailnet: "maple.example", Expires: time.Now().Add(120 * 24 * time.Hour).Unix(), Peers: 3}
	if c.Tailnet.Routes {
		s.Ways = append(s.Ways, tailnet.Way{To: "10.55.0.0/24", Approved: true}, tailnet.Way{To: "192.168.1.0/24", Approved: true})
	}
	if c.Tailnet.Exit { // this one still has to be approved
		s.Ways = append(s.Ways, tailnet.Way{To: "internet"})
	}
	return s
}

func (f *fakeTailnet) Peers() []tailnet.Peer {
	if f.Status().State != "on" {
		return []tailnet.Peer{}
	}
	return []tailnet.Peer{{Name: "desk", Host: "desk.tail1a2b3.ts.net", Address: "100.88.14.20", OS: "windows", Online: true},
		{Name: "nas", Host: "nas.tail1a2b3.ts.net", Address: "100.88.14.3", OS: "linux", Online: true},
		{Name: "phone", Host: "phone.tail1a2b3.ts.net", Address: "100.88.14.31", OS: "android", Online: false}}
}

func (f *fakeTailnet) Host() string { return f.Status().Host }
func (f *fakeTailnet) Apply() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.since = time.Now()
}
func (f *fakeTailnet) Leave() error { return nil }

type fakeSSH struct{ store *config.Store }

func (f fakeSSH) Apply(config.Config) {}
func (f fakeSSH) Running() (bool, string) {
	c := f.store.Get()
	return c.SSH, ""
}
func (f fakeSSH) Fingerprint() string { return "SHA256:7vGkqJ1o3pXm0rT5yCw2sZbN8uEaLdFhQ6iKxVtRn4Y" }

type fakeProbes struct {
	conf  func() config.Sensors
	store *sensors.Store
}

func (f *fakeProbes) Apply()              { go f.read() }
func (f *fakeProbes) ClockModule() string { return map[bool]string{true: "DS3231"}[f.conf().I2C] }
func (f *fakeProbes) Taken(pin int) string {
	return (&sensors.Poller{Conf: f.conf}).Taken(pin)
}
func (f *fakeProbes) Devices() ([]sensors.Device, map[string]string) {
	c, out, bad := f.conf(), []sensors.Device{}, map[string]string{}
	if c.I2C {
		out = append(out, sensors.Device{Name: "BME280", Where: "I2C 0x76"}, sensors.Device{Name: "BH1750", Where: "I2C 0x23"})
	}
	for _, p := range c.Probes {
		out = append(out, sensors.Device{Name: strings.ToUpper(p.Kind), Where: "GPIO " + itoa(p.Pin), Error: "No answer. Check its wires."})
	}
	return out, bad
}

func itoa(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

func (f *fakeProbes) read() {
	c, t := f.conf(), float64(time.Now().Unix())
	wave := func(period, size float64) float64 { return math.Round(math.Sin(t/period)*size*10) / 10 }
	if c.I2C {
		for _, r := range []sensors.Reading{
			{ID: "i2c-76-temperature", Name: "Temperature", Unit: "°C", Kind: "temperature", Source: "BME280", Value: 21.4 + wave(300, 1.5)},
			{ID: "i2c-76-humidity", Name: "Humidity", Unit: "%", Kind: "humidity", Source: "BME280", Value: 48 + wave(500, 6)},
			{ID: "i2c-76-pressure", Name: "Pressure", Unit: "hPa", Kind: "pressure", Source: "BME280", Value: 1013 + wave(4000, 3)},
			{ID: "i2c-23-light", Name: "Light", Unit: "lx", Kind: "light", Source: "BH1750", Value: 140 + 10*wave(200, 6)},
		} {
			_ = f.store.Add(r)
		}
	}
	_ = f.store.Add(sensors.Reading{ID: "log-water-tank", Name: "Water tank", Unit: "%", Source: "Your programs", Value: 73})
}

type fakeMQTT struct{ store *config.Store }

func (f fakeMQTT) Apply() {}
func (f fakeMQTT) State() (string, string) {
	c := f.store.Get()
	switch {
	case !c.MQTT.On:
		return "off", ""
	case strings.HasPrefix(c.MQTT.Host, "bad"):
		return "trouble", "The broker didn't accept that user name and password."
	}
	return "on", ""
}

type fakeUSB struct {
	mu    sync.Mutex
	only  bool
	files string
	size  int64
}

func (f *fakeUSB) Status(c config.USB) gadget.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := (&gadget.Port{Data: f.files, Only: func() bool { return f.only }}).Status(c)
	s.Present, s.Size, s.Free = true, f.size, 24<<30
	return s
}
func (f *fakeUSB) Apply(c config.USB) error {
	if c.Drive == "image" {
		if _, err := os.Stat(f.files + "/" + c.Image); err != nil {
			return config.ErrInvalid("The disk image " + c.Image + " isn't in Files any more.")
		}
	}
	return nil
}
func (f *fakeUSB) HandOver() error { return nil }
func (f *fakeUSB) Create(n int64) error {
	time.Sleep(700 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size = n
	return nil
}
func (f *fakeUSB) Delete() error { f.mu.Lock(); defer f.mu.Unlock(); f.size = 0; return nil }
func (f *fakeUSB) Type(s string, c config.USB) error {
	log.Printf("pretending to type %d letters", len(s))
	time.Sleep(300 * time.Millisecond)
	return (&gadget.Port{}).Check(s, c)
}
func (f *fakeUSB) Press(s string, c config.USB) error {
	log.Printf("pretending to press %s", s)
	return (&gadget.Port{}).CheckKeys(s, c)
}

// fakeApps shows the real descriptions, and pretends to run them.
type fakeApps struct {
	apps.Set
	mu sync.Mutex
	at map[string]time.Time
}

func (f *fakeApps) Apply(c map[string]config.App) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, a := range c {
		if _, on := f.at[id]; a.On && !on {
			f.at[id] = time.Now()
		} else if !a.On {
			delete(f.at, id)
		}
	}
}

func (f *fakeApps) List(c map[string]config.App) []apps.State {
	l := f.Set.List(c)
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range l {
		if at, on := f.at[l[i].ID]; on && time.Since(at) > 2*time.Second {
			l[i].Running, l[i].Ready, l[i].Since, l[i].Data = true, true, int64(time.Since(at).Seconds()), 2_400_000
		}
	}
	return l
}

func (f *fakeApps) Count(c map[string]config.App) (on, up int) {
	for _, a := range f.List(c) {
		if a.On {
			on++
		}
		if a.Running {
			up++
		}
	}
	return on, up
}
