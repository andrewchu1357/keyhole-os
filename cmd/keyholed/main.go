// Keyholed is the heart of Keyhole OS: one process that runs the networks,
// the web page, the pins and the owner's programs.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"keyhole/internal/apps"
	"keyhole/internal/config"
	"keyhole/internal/files"
	"keyhole/internal/gadget"
	"keyhole/internal/gpio"
	"keyhole/internal/helper"
	"keyhole/internal/logbuf"
	"keyhole/internal/mqtt"
	"keyhole/internal/netmgr"
	"keyhole/internal/netsrv"
	"keyhole/internal/notify"
	"keyhole/internal/programs"
	"keyhole/internal/sensors"
	"keyhole/internal/sshd"
	"keyhole/internal/sys"
	"keyhole/internal/tailnet"
	"keyhole/internal/term"
	"keyhole/internal/update"
	"keyhole/internal/wake"
	"keyhole/internal/web"
	"keyhole/internal/zones"
	ui "keyhole/web"
)

// Version is set when the system is built.
var Version = "dev"

const (
	bootDir  = "/boot"
	dataDir  = "/data"
	stateDir = "/data/keyhole"
	filesDir = "/data/files"
	runDir   = "/run/keyhole"
)

func main() {
	if filepath.Base(os.Args[0]) == "keyhole" {
		os.Exit(command(os.Args[1:]))
	}
	if len(os.Args) == 3 && os.Args[1] == "add-storage" { // used by boot.sh on first start
		if err := sys.AddStorage(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "add-storage:", err)
			os.Exit(1)
		}
		return
	}
	if simulate() { // only in builds for development
		return
	}
	daemon()
}

func daemon() {
	// Tuned for 512 MB of RAM shared with whatever the owner runs.
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(64 << 20)
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("-800"), 0o644)
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, -5)
	os.MkdirAll(runDir, 0o755)

	logs := logbuf.New(filepath.Join(runDir, "log"))
	log.SetFlags(0)
	log.SetOutput(logs)
	board := sys.Detect()
	log.Printf("keyhole OS %s on %s", Version, board.Model)

	stopDog := make(chan struct{})
	go sys.Watchdog(stopDog)

	light := &sys.Light{}
	meter := &sys.Meter{Data: filesDir}
	clock := &sys.Clock{Path: filepath.Join(stateDir, "clock")}
	clock.Restore()

	first, notes := config.FirstStart(config.CardFile(filepath.Join(bootDir, "keyhole.txt")), board.Suffix())
	for _, n := range notes {
		log.Print(n)
	}
	store, note, err := config.Open(filepath.Join(stateDir, "config.json"), first)
	if err != nil {
		log.Fatalf("settings: %v", err)
	}
	if note != "" {
		log.Print(note)
	}
	helper.Cleanup()
	ssh := &sshd.Server{Dir: stateDir, Run: filepath.Join(runDir, "ssh")}
	tail := &tailnet.Net{Dir: filepath.Join(stateDir, "tailscale"), Socket: filepath.Join(runDir, "tailscaled.sock"), Program: "/usr/sbin/tailscaled", Store: store}
	forgetOwner(store, first, func() {
		ssh.Forget()
		if err := tailnet.Forget(tail.Dir); err != nil {
			log.Printf("tailscale: %v", err)
		}
	})

	fileStore, err := files.Open(filesDir, true)
	if err != nil {
		log.Fatalf("files: %v", err)
	}

	cmdline, _ := os.ReadFile("/proc/cmdline")
	updates := &update.Updater{Boot: bootDir, Slot: update.RunningSlot(string(cmdline)), State: filepath.Join(stateDir, "update.json"),
		WithRW: func(f func() error) error { return sys.WithBoot(bootDir, f) }}
	updates.Settle()

	progs := &programs.Set{Dir: filesDir, Privileged: true, Name: func() string { c := store.Get(); return c.Name }}

	progs.Zone = func() (*time.Location, string) { c := store.Get(); return zone(c.Zone) }

	readings := &sensors.Store{Path: filepath.Join(stateDir, "readings")}
	if err := readings.Load(); err != nil {
		log.Printf("sensors: %v", err)
	}
	probes := &sensors.Poller{Store: readings, Clock: clock, Overlays: "/usr/share/keyhole/overlays",
		Conf: func() config.Sensors { c := store.Get(); return c.Sensors }}
	progs.Reading = readings.Value

	addons := &apps.Set{Dir: filepath.Join(bootDir, updates.Slot, "apps"), Run: filepath.Join(runDir, "apps"), Data: filepath.Join(dataDir, "apps"), Files: filesDir}
	addons.Open()
	alerts := &notify.Sender{Conf: func() (string, string) { c := store.Get(); return c.Notify.URL, c.Name }}
	progs.Failed = func(name, how string) {
		if store.Get().Notify.Programs {
			alerts.Once("program "+name, time.Hour, "“"+name+"”: "+how)
		}
	}
	port := &gadget.Port{Serial: board.Serial, Data: dataDir, Files: filesDir, Only: func() bool { return !board.Radio }}

	leaving := func() { // tidy up before the power goes
		progs.Close()
		addons.Close()
		if err := port.HandOver(); err != nil {
			log.Printf("usb: %v", err)
		}
		if err := readings.Save(); err != nil {
			log.Printf("sensors: %v", err)
		}
		clock.Remember()
		saveLog(logs)
	}
	power := &sys.Power{Data: dataDir, Before: func() {
		light.Show(sys.LightWaiting)
		leaving()
	}}

	net := netmgr.New(store)
	net.Serial, net.HasRadio = board.Serial, board.Radio
	net.SetClock = clock.FromInternet
	net.Port, net.Tailnet, net.Filter = port, tail, addons.Filter
	net.Memo = filepath.Join(stateDir, "home-channel")
	net.Blocker = &netsrv.Blocker{Path: filepath.Join(stateDir, "blocklist"), URL: netsrv.BlockList}
	tail.Changed, tail.Near = net.Apply, net.Near
	net.Moved = tail.Apply
	net.Trouble = func(why string) { sys.Report(bootDir, why) }
	net.Restart = func(why string) {
		log.Printf("restarting: %s", why)
		sys.Report(bootDir, why)
		power.Restart()
	}

	pins, err := gpio.Open()
	if err != nil {
		log.Printf("pins: %v", err)
	} else {
		pins.Taken = probes.Taken
	}
	conf := store.Get()
	net.Blocker.Set(conf.BlockAds, conf.AllowNames, conf.BlockNames)
	for n, p := range conf.Pins {
		if err := pins.Set(n, p); err != nil {
			log.Printf("pins: GPIO %d: %v", n, err)
		}
	}
	progs.Pin = pins.Level
	progs.Pins = func(list []int) { pins.Watch("programs", list, gpio.Quick, progs.Look) }
	clock.Moved = progs.Look
	progs.Load(conf.Programs, true)
	history := &sys.History{Meter: &sys.Meter{Data: filesDir}}
	go history.Run()
	terms := terminals(store, filesDir, progs)

	link := &mqtt.Link{Conf: store.Get, Version: Version, Model: board.Model, Serial: board.Serial,
		Pins: func() []mqtt.Pin {
			c, out := store.Get(), []mqtt.Pin{}
			for n := range c.Pins {
				if p, err := pins.Get(n); err == nil && (p.Mode == "in" || p.Mode == "out") {
					out = append(out, mqtt.Pin{N: n, Out: p.Mode == "out", High: p.High})
				}
			}
			return out
		},
		Switch: func(n int, on bool) error {
			if err := pins.Set(n, config.Pin{Mode: "out", High: on}); err != nil {
				return err
			}
			return store.Update(func(c *config.Config) error {
				if p, ok := c.Pins[n]; ok {
					p.High = on
					c.Pins[n] = p
				}
				return nil
			})
		}}
	link.Watch = func(on bool) {
		var all []int
		for n := gpio.First; on && n <= gpio.Last; n++ {
			all = append(all, n)
		}
		pins.Watch("mqtt", all, time.Second, link.Look)
	}
	readings.Hear(func(r sensors.Reading) {
		progs.Heard()
		if state, _ := link.State(); state != "on" {
			return
		}
		c := store.Get()
		if n := c.Sensors.Names[r.ID]; n != "" {
			r.Name = n
		}
		link.Send(mqtt.Value{ID: r.ID, Name: r.Name, Unit: r.Unit, Class: r.Kind, Value: r.Value})
	})

	storage, _ := os.ReadFile(filepath.Join(runDir, "storage"))
	srv := &web.Server{
		Store: store, Net: net, Pins: pins, Power: power, Files: fileStore, Programs: progs, Updates: updates,
		Clock: clock, Meter: meter, History: history, Terms: terms, Log: logs, Board: board, Version: Version,
		Assets: ui.Assets(), Storage: strings.TrimSpace(string(storage)),
		SSH: ssh, Blocker: net.Blocker, Tailnet: tail, Sensors: readings, Probes: probes, MQTT: link, USB: port, Apps: addons, Notify: alerts, Wake: wake.Send,
		Erase: func() error {
			return sys.WithBoot(bootDir, func() error { return os.WriteFile(filepath.Join(bootDir, "factory-reset"), nil, 0o644) })
		},
		Report: func(w io.Writer) error {
			c := exec.Command("/usr/libexec/keyhole/report.sh", "asked for from the web page")
			c.Stdout = w
			return c.Run()
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go serveHTTP(srv.Handler())
	go serveScripts(&scripts{Net: net, Pins: pins, Sensors: readings, Conf: store.Get, USB: port, Notify: alerts})
	go alerts.Run(ctx)
	go sys.WatchKernel(ctx, func(line string, old bool) {
		meter.Kernel(line)
		if !old {
			net.Kernel(line)
		}
	})
	go watchBoard(ctx, store, meter, tail, probes, alerts)
	go progs.Watch(ctx)
	go probes.Run(ctx)
	go link.Run(ctx)
	go tail.Loop(ctx)
	go func() {
		ssh.Apply(store.Get())
		addons.Apply(store.Get().Apps)
	}()
	looked := make(chan struct{}, 1)
	net.Looked = func() {
		select {
		case looked <- struct{}{}:
		default:
		}
	}
	go tend(ctx, looked, store, net, tail, readings, light, clock, updates, power)
	net.Run(ctx)

	// Only reached when init is shutting the system down some other way.
	leaving()
	close(stopDog)
}

// watchBoard tells the owner about trouble that would otherwise only show on
// the page.
func watchBoard(ctx context.Context, store *config.Store, meter *sys.Meter, tail *tailnet.Net, probes *sensors.Poller, note *notify.Sender) {
	wasOn := false
	var quiet silence
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c := store.Get()
		if !c.Notify.Board || c.Notify.URL == "" {
			continue
		}
		h := meter.Read()
		if h.HadWeak { // once for each start: it may have been over in a moment
			note.Once("power", 90*24*time.Hour, "The power supply couldn't keep up. Use a better one or a shorter cable, before files get damaged.")
		}
		if h.Hot {
			note.Once("hot", 12*time.Hour, fmt.Sprintf("It's %.0f °C, so it slows down to cool off.", h.Temp))
		}
		if h.DiskTotal > 0 && h.DiskFree < h.DiskTotal/20 {
			note.Once("full", 24*time.Hour, fmt.Sprintf("The SD card is nearly full: %d MB left.", h.DiskFree>>20))
		}
		switch tail.State() {
		case "on":
			wasOn = true
		case "signin":
			if wasOn {
				note.Once("tailscale", 24*time.Hour, "Tailscale needs you to sign in again. The link is on the Network page.")
			}
		}
		list, _ := probes.Devices()
		for _, name := range quiet.look(list, c.Sensors, 10) { // five minutes
			note.Once("sensor "+name, 12*time.Hour, "The "+name+" has stopped answering. Check its wires.")
		}
	}
}

// zone returns a time zone's clock and rule, remembering the last one asked for.
var zone = func() func(string) (*time.Location, string) {
	var mu sync.Mutex
	var name, rule string
	loc := time.UTC
	return func(n string) (*time.Location, string) {
		mu.Lock()
		defer mu.Unlock()
		if n != name {
			name, loc, rule = n, zones.Load(n), zones.Rule(n)
		}
		return loc, rule
	}
}()

// terminals is the set of shells opened from the page.
func terminals(store *config.Store, dir string, progs *programs.Set) *term.Set {
	return &term.Set{Dir: dir, Env: func() []string {
		c := store.Get()
		env := []string{"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/root", "USER=root", "SHELL=/bin/sh",
			"TERM=xterm-256color", "LANG=C.UTF-8", "ENV=/etc/profile.d/keyhole.sh", "KEYHOLE_NAME=" + c.Hostname()}
		if _, rule := progs.Zone(); rule != "" {
			env = append(env, "TZ="+rule)
		}
		return env
	}}
}

// forgetOwner handles a forgotten password: a "reset-password" file on the SD
// card, noticed at start-up, sends the device back through setup without
// touching anything the owner has stored. An unclaimed device also always
// follows keyhole.txt.
func forgetOwner(store *config.Store, first config.Config, forget func()) {
	marker := filepath.Join(runDir, "reset-password")
	_, err := os.Stat(marker)
	reset := err == nil
	c := store.Get()
	if !reset && (c.Claimed() || c.Hotspot == first.Hotspot && c.Country == first.Country) {
		return
	}
	err = store.Update(func(c *config.Config) error {
		c.CloseDoors()
		c.Hotspot = first.Hotspot
		if first.Country != "" {
			c.Country = first.Country
		}
		return nil
	})
	if err != nil {
		log.Printf("settings: %v", err)
		return
	}
	forget()
	if reset {
		log.Print("the owner password was reset from the SD card; waiting to be set up again")
		os.Remove(marker)
	}
}

func saveLog(l *logbuf.Buffer) {
	_ = os.WriteFile(filepath.Join(stateDir, "last-log.txt"), []byte(strings.Join(l.Lines(1000), "\n")+"\n"), 0o600)
}

func serveHTTP(h http.Handler) {
	s := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second,
		MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	for {
		l, err := net.Listen("tcp4", ":80")
		if err == nil {
			err = s.Serve(l)
		}
		log.Printf("web: %v", err)
		if errors.Is(err, http.ErrServerClosed) {
			return
		}
		time.Sleep(2 * time.Second)
	}
}

// tend does the slow background chores. It takes its turn after each look at
// the networks, which come right after anything changes. In case that part
// gets stuck, which a bad update might do, it also has a clock of its own.
func tend(ctx context.Context, looked <-chan struct{}, store *config.Store, net *netmgr.Manager, tail *tailnet.Net, readings *sensors.Store, light *sys.Light, clock *sys.Clock, updates *update.Updater, power *sys.Power) {
	started := time.Now()
	saved := time.Now()
	var goodSince time.Time
	hostname, hosts := "", ""
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-looked:
		case <-t.C:
		}
		c := store.Get()
		if h := c.Hostname(); h != hostname {
			hostname = h
			_ = syscall.Sethostname([]byte(h))
		}
		if h := "127.0.0.1\tlocalhost " + hostname + "\n" + tail.Hosts(); h != hosts {
			hosts = h
			_ = config.WriteFile("/etc/hosts", []byte(h), 0o644)
		}
		reachable := net.Reachable()
		switch {
		case !reachable && time.Since(started) > 90*time.Second:
			light.Show(sys.LightTrouble)
		case !reachable: // leave the light showing activity while starting
		case !c.Claimed():
			light.Show(sys.LightWaiting)
		case c.LightOff:
			light.Show(sys.LightOff)
		default:
			light.Show(sys.LightOn)
		}

		if updates.OnTrial() {
			if !reachable {
				goodSince = time.Time{}
			} else if goodSince.IsZero() {
				goodSince = time.Now()
			}
			if !goodSince.IsZero() && time.Since(goodSince) > time.Minute {
				if err := updates.Keep(); err != nil {
					log.Printf("update: %v", err)
					goodSince = time.Now()
				}
			} else if time.Since(started) > 8*time.Minute {
				log.Print("update: the new version can't be reached; going back to the old one")
				power.Restart()
				return
			}
		}
		if time.Since(saved) > time.Hour {
			saved = time.Now()
			clock.Remember()
			if err := readings.Save(); err != nil {
				log.Printf("sensors: %v", err)
			}
		}
	}
}
