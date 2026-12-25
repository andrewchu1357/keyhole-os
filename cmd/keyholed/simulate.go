//go:build dev

package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"keyhole/internal/auth"
	"keyhole/internal/config"
	"keyhole/internal/files"
	"keyhole/internal/gpio"
	"keyhole/internal/logbuf"
	"keyhole/internal/netmgr"
	"keyhole/internal/netsrv"
	"keyhole/internal/notify"
	"keyhole/internal/programs"
	"keyhole/internal/sensors"
	"keyhole/internal/sys"
	"keyhole/internal/update"
	"keyhole/internal/web"
)

// The simulator runs the real web server against pretend hardware, for
// working on the page without a Pi. Build with: go build -tags dev

type fakeNet struct {
	store *config.Store
	radio bool
	mu    sync.Mutex
	since time.Time
	home  string
}

func (f *fakeNet) Status() netmgr.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.store.Get()
	var s netmgr.Status
	s.USB = netmgr.USBStatus{Present: true, Connected: !f.radio, Address: "10.55.1.1"}
	s.Wired = []netmgr.WiredStatus{}
	s.Clients = []netmgr.Client{}
	if !f.radio {
		s.Wifi.ScanAge = -1
		s.Wifi.Networks = []netmgr.Network{}
		s.Clients = append(s.Clients, netmgr.Client{Name: "ThinkPad", IP: "10.55.1.31", MAC: "06:1c:22:9a:10:02", Via: "usb"})
		return s
	}
	s.Wifi = netmgr.WifiStatus{Present: true, Hotspot: "on", Channel: 6, Address: "10.55.0.1", ScanAge: int(time.Since(f.since).Seconds()),
		Networks: []netmgr.Network{
			{SSID: "Maple House", Signal: -47, Channel: 6, Lock: "password"},
			{SSID: "BT-7XK2QF", Signal: -61, Channel: 1, Lock: "password"},
			{SSID: "Cafe Lento Guest", Signal: -68, Channel: 11, Lock: "open"},
			{SSID: "Studio 4 – 5th floor", Signal: -74, Channel: 11, Lock: "password"},
			{SSID: "OfficeSecure", Signal: -79, Channel: 1, Lock: "unsupported"},
		}}
	if !c.Claimed() {
		return s
	}
	s.Clients = []netmgr.Client{
		{Name: "Pixel-9", IP: "10.55.0.84", MAC: "5e:22:10:aa:01:9f", Via: "wifi", Signal: -44},
		{Name: "", IP: "10.55.0.131", MAC: "a4:cf:12:55:0b:71", Via: "wifi", Signal: -67},
	}
	if c.Home != nil {
		s.Wifi.HomeSSID = c.Home.SSID
		if time.Since(f.since) < 6*time.Second {
			s.Wifi.Home = "joining"
		} else if f.home != "" {
			s.Wifi.Home, s.Wifi.HomeNote = f.home, "That password wasn't accepted."
		} else {
			s.Wifi.Home, s.Wifi.HomeIP, s.Wifi.HomeSignal, s.Online = "joined", "192.168.1.62", -47, true
		}
	}
	return s
}
func (f *fakeNet) Apply() { f.mu.Lock(); f.since = time.Now(); f.mu.Unlock() }
func (f *fakeNet) Scan(ctx context.Context) error {
	time.Sleep(1500 * time.Millisecond)
	f.mu.Lock()
	f.since = time.Now().Add(-10 * time.Second)
	f.mu.Unlock()
	return nil
}
func (f *fakeNet) Allowed(from, to netip.Addr) bool { return true }

type fakePins struct {
	mu    sync.Mutex
	m     map[int]config.Pin
	taken func(int) string
}

func (f *fakePins) Set(n int, p config.Pin) error {
	if n < gpio.First || n > gpio.Last {
		return config.ErrInvalid(fmt.Sprintf("GPIO %d can't be used.", n))
	}
	if by := f.taken; by != nil && p.Mode != "" && by(n) != "" {
		return config.ErrInvalid(fmt.Sprintf("GPIO %d is used by %s. Change that on the Sensors page first.", n, by(n)))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Mode == "" {
		delete(f.m, n)
	} else {
		f.m[n] = p
	}
	return nil
}
func (f *fakePins) Get(n int) (gpio.Pin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.taken != nil && f.taken(n) != "" {
		return gpio.Pin{BCM: n, Mode: "busy", Owner: f.taken(n)}, nil
	}
	p := f.m[n]
	g := gpio.Pin{BCM: n, Mode: p.Mode, Pull: p.Pull, High: p.High}
	if p.Mode == "in" {
		g.High = p.Pull == "up" != (time.Now().Unix()/4%2 == 0)
	}
	return g, nil
}
func (f *fakePins) All() ([]gpio.Pin, error) {
	var out []gpio.Pin
	for i := gpio.First; i <= gpio.Last; i++ {
		p, _ := f.Get(i)
		out = append(out, p)
	}
	return out, nil
}

func (f *fakePins) InUse() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.m) }
func (f *fakePins) Level(n int) (bool, bool) {
	p, _ := f.Get(n)
	return p.High, p.Mode != ""
}

type fakePower struct{}

func (fakePower) Off()       { log.Print("pretending to switch off") }
func (fakePower) Restart()   { log.Print("pretending to restart") }
func (fakePower) TryUpdate() { log.Print("pretending to restart into the update") }

func simulate() bool {
	listen := flag.String("listen", "127.0.0.1:18090", "address to serve on")
	dir := flag.String("dir", "", "folder for pretend storage (required)")
	uiDir := flag.String("ui", "web/src", "folder with the page's files")
	board := flag.String("board", "Raspberry Pi Zero 2 W Rev 1.0", "model to pretend to be")
	owner := flag.String("owner", "", "start already set up, with this owner password")
	tailState := flag.String("tailnet", "", "pretend state of Tailscale")
	addonDir := flag.String("apps", "apps", "folder with the apps' descriptions")
	homeState := flag.String("home", "", "pretend result of joining the home network")
	flag.Parse()
	if *dir == "" {
		log.Fatal("give -dir")
	}
	logs := logbuf.New("")
	log.SetFlags(0)
	log.SetOutput(io.MultiWriter(os.Stderr, logs))

	b := sys.Board{Model: *board, Kind: "zero-2-w", Serial: "00000000deadbeef", Radio: true}
	switch {
	case *board == "Raspberry Pi Zero W Rev 1.1":
		b.Kind = "zero-w"
	case *board == "Raspberry Pi Zero Rev 1.3":
		b.Kind, b.Radio = "zero", false
	}
	first, _ := config.FirstStart(nil, b.Suffix())
	store, _, err := config.Open(filepath.Join(*dir, "config.json"), first)
	if err != nil {
		log.Fatal(err)
	}
	c := store.Get()
	if *owner != "" && !c.Claimed() {
		h, _ := auth.Hash(*owner)
		if err := store.Update(func(c *config.Config) error {
			c.OwnerHash, c.Name, c.Country, c.ShareInternet = h, "Attic Pi", "GB", true
			c.Hotspot = config.Hotspot{SSID: "Attic Pi", Password: "seven-green-kettles"}
			c.Home = &config.Home{SSID: "Maple House"}
			c.Programs = []config.Program{
				{ID: "a1", Name: "Door sensor", Command: "while true; do echo \"$(date +%T) door closed\"; sleep 3; done", Autostart: true},
				{ID: "a2", Name: "Nightly backup", Command: "sh backup.sh", When: "times", At: "03:00"},
				{ID: "a3", Name: "Doorbell", Command: "echo \"$(date +%T) ding dong\"", When: "pin", Pin: 27, Edge: "low"},
				{ID: "a4", Name: "Weather upload", Command: "echo sending; sleep 1; echo 'no answer from the server'; exit 2", When: "times", Every: 15}}
			c.Zone = "Europe/London"
			c.Sensors = config.Sensors{I2C: true, Names: map[string]string{"i2c-76-temperature": "Attic"}}
			c.Programs = append(c.Programs, config.Program{ID: "a5", Name: "Too warm", Command: "echo \"fan on at $KEYHOLE_READING\"", When: "reading", Reading: "i2c-76-temperature", Edge: "above", Limit: 28})
			c.Pins = map[int]config.Pin{17: {Mode: "out", High: true}, 27: {Mode: "in", Pull: "up"}, 22: {Mode: "out"}}
			return nil
		}); err != nil {
			log.Fatal(err)
		}
	}
	fdir := filepath.Join(*dir, "files")
	fst, err := files.Open(fdir, false)
	if err != nil {
		log.Fatal(err)
	}
	boot := filepath.Join(*dir, "boot")
	os.MkdirAll(boot, 0o755)
	if _, err := os.Stat(boot + "/config.txt"); err != nil {
		os.WriteFile(boot+"/config.txt", []byte("os_prefix=a/\n"), 0o644)
	}
	progs := &programs.Set{Dir: fdir, Name: func() string { c := store.Get(); return c.Name }}
	pins := &fakePins{m: map[int]config.Pin{}}
	for n, p := range store.Get().Pins {
		pins.Set(n, p)
	}
	progs.Zone = func() (*time.Location, string) { c := store.Get(); return zone(c.Zone) }
	progs.Pin = pins.Level
	progs.Load(store.Get().Programs, true)
	go progs.Watch(context.Background())
	history := &sys.History{Meter: &sys.Meter{Data: fdir}}
	history.Pretend()
	readings := &sensors.Store{Path: filepath.Join(*dir, "readings")}
	readings.Pretend("i2c-76-temperature", 21, 3)
	readings.Pretend("i2c-76-humidity", 48, 9)
	readings.Pretend("i2c-76-pressure", 1013, 6)
	readings.Pretend("i2c-23-light", 140, 120)
	readings.Pretend("log-water-tank", 74, 4)
	probes := &fakeProbes{store: readings, conf: func() config.Sensors { c := store.Get(); return c.Sensors }}
	pins.taken = probes.Taken
	progs.Reading = readings.Value
	go func() {
		for ; ; time.Sleep(5 * time.Second) {
			probes.read()
		}
	}()
	addons := &fakeApps{at: map[string]time.Time{}}
	addons.Dir, addons.Data, addons.Files = pretendApps(*addonDir, filepath.Join(*dir, "app-list")), filepath.Join(*dir, "apps"), fdir
	addons.Open()
	addons.Apply(store.Get().Apps)
	blocker := &netsrv.Blocker{Path: filepath.Join(*dir, "blocklist"), URL: "http://127.0.0.1:1/none"}
	blocker.Pretend()
	blocker.Set(c.BlockAds, c.AllowNames, c.BlockNames)
	s := &web.Server{
		Store: store, Net: &fakeNet{store: store, radio: b.Radio, since: time.Now().Add(-time.Minute), home: *homeState}, Pins: pins,
		Power: fakePower{}, Files: fst, Programs: progs,
		Updates: &update.Updater{Boot: boot, Slot: "a", State: *dir + "/update.json", WithRW: func(f func() error) error { return f() }},
		Clock:   &sys.Clock{Path: *dir + "/clock"}, Meter: &sys.Meter{Data: fdir}, History: history, Terms: terminals(store, fdir, progs), Log: logs, Board: b, Version: "0.4.0",
		Assets: os.DirFS(*uiDir),
		SSH:    fakeSSH{store}, Blocker: blocker, Tailnet: &fakeTailnet{store: store, since: time.Now().Add(-time.Minute), state: *tailState},
		Sensors: readings, Probes: probes, MQTT: fakeMQTT{store}, USB: &fakeUSB{only: !b.Radio, files: fdir}, Apps: addons,
		Notify: &notify.Sender{Conf: func() (string, string) { c := store.Get(); return c.Notify.URL, c.Name }}, Wake: func(net.HardwareAddr) error { return nil },
		Erase:  func() error { log.Print("pretending to erase"); return nil },
		Report: func(w io.Writer) error { _, err := io.WriteString(w, "simulated report\n"); return err },
	}
	log.Printf("simulated Keyhole on http://%s", *listen)
	log.Fatal(http.ListenAndServe(*listen, s.Handler()))
	return true
}

// pretendApps lays the apps' descriptions out the way they are on the card.
func pretendApps(from, to string) string {
	os.MkdirAll(to, 0o755)
	list, _ := filepath.Glob(filepath.Join(from, "*", "app.json"))
	for _, f := range list {
		b, _ := os.ReadFile(f)
		name := filepath.Join(to, filepath.Base(filepath.Dir(f)))
		os.WriteFile(name+".json", bytes.Replace(b, []byte(`"about"`), []byte(`"version": "1.0", "about"`), 1), 0o644)
		os.WriteFile(name+".sqfs", make([]byte, 3<<20), 0o644)
	}
	return to
}
