package web

import (
	"context"
	"encoding/csv"
	"log"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"keyhole/internal/apps"
	"keyhole/internal/config"
	"keyhole/internal/gadget"
	"keyhole/internal/gpio"
	"keyhole/internal/sensors"
	"keyhole/internal/sshd"
	"keyhole/internal/tailnet"
)

// Tailnet is the owner's Tailscale network.
type Tailnet interface {
	Status() tailnet.Status
	Glance() tailnet.Status
	Peers() []tailnet.Peer
	Host() string
	Apply()
	Leave() error
}

// SSH is the SSH server.
type SSH interface {
	Apply(config.Config)
	Running() (bool, string)
	Fingerprint() string
}

// Probes finds the sensors on the pins.
type Probes interface {
	Devices() ([]sensors.Device, map[string]string)
	ClockModule() string // the chip that keeps the time while the board is off
	Apply()
}

// MQTT passes readings on to a broker.
type MQTT interface {
	State() (state, note string)
	Apply()
}

// USB is the USB data port.
type USB interface {
	Status(config.USB) gadget.Status
	Apply(config.USB) error
	HandOver() error
	Create(int64) error
	Delete() error
	Type(string, config.USB) error
	Press(string, config.USB) error
}

// Apps are the add-ons.
type Apps interface {
	List(map[string]config.App) []apps.State
	Count(map[string]config.App) (on, running int)
	Check(id string, typed, old map[string]string) (map[string]string, error)
	Apply(map[string]config.App)
	Log(id string) (string, error)
	Wipe(id string) error
}

// Notifier tells the owner's phone about things.
type Notifier interface {
	State() (waiting int, err string, last time.Time)
	Try(ctx context.Context, text string) error
}

// Notifications

func (s *Server) getNotify(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get().Notify
	waiting, why, last := s.Notify.State()
	out := map[string]any{"url": c.URL, "programs": c.Programs, "board": c.Board, "waiting": waiting, "error": why, "last": int64(0)}
	if !last.IsZero() {
		out["last"] = last.Unix()
	}
	return out, nil
}

func (s *Server) setNotify(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		URL             *string
		Programs, Board *bool
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error {
		if q.URL != nil {
			c.Notify.URL = strings.TrimSpace(*q.URL)
		}
		if q.Programs != nil {
			c.Notify.Programs = *q.Programs
		}
		if q.Board != nil {
			c.Notify.Board = *q.Board
		}
		return nil
	})
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.Notify.Try(r.Context(), "This is a test. Notifications work."); err != nil {
		return nil, config.ErrInvalid("That didn't work: " + err.Error() + ".")
	}
	return nil, nil
}

// Waking other computers

func (s *Server) getMachines(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{"items": append([]config.Machine{}, s.Store.Get().Machines...)}, nil
}

func (s *Server) addMachine(w http.ResponseWriter, r *http.Request) (any, error) {
	var q config.Machine
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error {
		c.Machines = append(c.Machines, q)
		return nil
	})
}

func (s *Server) dropMachine(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Name string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error {
		c.Machines = slices.DeleteFunc(c.Machines, func(m config.Machine) bool { return m.Name == q.Name })
		return nil
	})
}

// nameDevice remembers what the owner calls something on Keyhole's networks.
func (s *Server) nameDevice(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ MAC, Name string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error {
		if q.Name = strings.TrimSpace(q.Name); q.Name == "" { // back to what it calls itself
			delete(c.Devices, q.MAC)
			return nil
		}
		if c.Devices == nil {
			c.Devices = map[string]string{}
		}
		c.Devices[q.MAC] = q.Name
		return nil
	})
}

func (s *Server) wakeMachine(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Name string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	for _, m := range s.Store.Get().Machines {
		if m.Name == q.Name {
			mac, err := net.ParseMAC(m.MAC)
			if err != nil {
				return nil, err
			}
			return nil, s.Wake(mac)
		}
	}
	return nil, config.ErrInvalid("That computer isn't on the list any more.")
}

// SSH

func (s *Server) getSSH(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	list := []map[string]string{}
	for _, k := range c.SSHKeys {
		kind, _, _ := strings.Cut(k.Key, " ")
		list = append(list, map[string]string{"name": k.Name, "kind": kind, "print": sshd.Print(k.Key)})
	}
	on, note := s.SSH.Running()
	out := map[string]any{"on": c.SSH, "running": on, "note": note, "keys": list}
	if c.SSH {
		out["host"] = s.SSH.Fingerprint()
	}
	return out, nil
}

func (s *Server) setSSH(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ On bool }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		if q.On && len(c.SSHKeys) == 0 {
			return config.ErrInvalid("Add the key of your computer first.")
		}
		c.SSH = q.On
		return nil
	})
	if err == nil {
		s.SSH.Apply(s.Store.Get())
	}
	return nil, err
}

func (s *Server) addKey(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Name, Key string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	k, err := sshd.Parse(q.Key)
	if err != nil {
		return nil, err
	}
	if n := strings.TrimSpace(q.Name); n != "" {
		k.Name = n
	}
	if k.Name = cut(k.Name, 60); k.Name == "" {
		k.Name = "Unnamed key"
	}
	err = s.Store.Update(func(c *config.Config) error {
		if slices.ContainsFunc(c.SSHKeys, func(o config.SSHKey) bool { return o.Key == k.Key }) {
			return config.ErrInvalid("That key is already on the list.")
		}
		if len(c.SSHKeys) >= sshd.MaxKeys {
			return config.ErrInvalid("That's as many keys as Keyhole keeps. Remove one first.")
		}
		if len(c.SSHKeys) == 0 { // adding the first key is asking for SSH
			c.SSH = true
		}
		c.SSHKeys = append(c.SSHKeys, k)
		return nil
	})
	if err == nil {
		log.Printf("ssh: added the key %q", k.Name)
		s.SSH.Apply(s.Store.Get())
	}
	return nil, err
}

func (s *Server) dropKey(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Print string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		c.SSHKeys = slices.DeleteFunc(c.SSHKeys, func(k config.SSHKey) bool { return sshd.Print(k.Key) == q.Print })
		c.SSH = c.SSH && len(c.SSHKeys) > 0
		return nil
	})
	if err == nil {
		s.SSH.Apply(s.Store.Get())
	}
	return nil, err
}

func cut(s string, n int) string {
	r := []rune(s)
	return string(r[:min(len(r), n)])
}

// Ad blocking

func (s *Server) getBlocking(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	return map[string]any{"status": s.Blocker.Status(), "lately": s.Blocker.Lately(),
		"allow": append([]string{}, c.AllowNames...), "block": append([]string{}, c.BlockNames...)}, nil
}

func (s *Server) setBlocking(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		On    *bool
		Allow *[]string
		Block *[]string
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		if q.On != nil {
			c.BlockAds = *q.On
		}
		if q.Allow != nil {
			c.AllowNames = *q.Allow
		}
		if q.Block != nil {
			c.BlockNames = *q.Block
		}
		return nil
	})
	if err == nil {
		c := s.Store.Get()
		s.Blocker.Set(c.BlockAds, c.AllowNames, c.BlockNames)
	}
	return nil, err
}

// Tailscale

func (s *Server) getTailnet(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	return map[string]any{"status": s.Tailnet.Status(), "peers": s.Tailnet.Peers(), "on": c.Tailnet.On, "share": c.Tailnet.Share, "routes": c.Tailnet.Routes, "exit": c.Tailnet.Exit, "server": c.Tailnet.Server}, nil
}

func (s *Server) setTailnet(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		On      *bool   `json:"on"`
		AuthKey *string `json:"authKey"`
		Server  *string `json:"server"`
		Share   *bool   `json:"share"`
		Routes  *bool   `json:"routes"`
		Exit    *bool   `json:"exit"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		t := &c.Tailnet
		if q.On != nil {
			t.On = *q.On
		}
		if q.AuthKey != nil {
			t.AuthKey = strings.TrimSpace(*q.AuthKey)
		}
		if q.Server != nil {
			t.Server = strings.TrimSpace(*q.Server)
		}
		if q.Share != nil {
			t.Share = *q.Share
		}
		if q.Routes != nil {
			t.Routes = *q.Routes
		}
		if q.Exit != nil {
			t.Exit = *q.Exit
		}
		return nil
	})
	if err == nil {
		s.Tailnet.Apply()
		s.Net.Apply()
	}
	return nil, err
}

func (s *Server) leaveTailnet(w http.ResponseWriter, r *http.Request) (any, error) {
	err := s.Store.Update(func(c *config.Config) error { c.Tailnet = config.Tailnet{}; return nil })
	if err != nil {
		return nil, err
	}
	err = s.Tailnet.Leave()
	s.Net.Apply()
	return nil, err
}

// Sensors

func (s *Server) getSensors(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	list := s.Sensors.List()
	for i := range list {
		if n := c.Sensors.Names[list[i].ID]; n != "" {
			list[i].Name = n
		}
		list[i].Hidden = slices.Contains(c.Sensors.Hidden, list[i].ID)
	}
	dev, trouble := s.Probes.Devices()
	state, note := s.MQTT.State()
	return map[string]any{"readings": list, "devices": dev, "trouble": trouble,
		"i2c": c.Sensors.I2C, "oneWire": c.Sensors.OneWire, "probes": append([]config.Probe{}, c.Sensors.Probes...),
		"mqtt": map[string]any{"on": c.MQTT.On, "host": c.MQTT.Host, "port": c.MQTT.Port, "user": c.MQTT.User, "topic": c.MQTT.Topic,
			"hasPassword": c.MQTT.Password != "", "state": state, "note": note}}, nil
}

func (s *Server) sensorsDay(w http.ResponseWriter, r *http.Request) (any, error) {
	return s.Sensors.Quarters(), nil
}

func (s *Server) setSensors(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		I2C     *bool           `json:"i2c"`
		OneWire *bool           `json:"oneWire"`
		Probes  *[]config.Probe `json:"probes"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	was := s.Store.Get()
	next := was.Sensors
	if q.I2C != nil {
		next.I2C = *q.I2C
	}
	if q.OneWire != nil {
		next.OneWire = *q.OneWire
	}
	if q.Probes != nil {
		if len(*q.Probes) > 8 {
			return nil, config.ErrInvalid("Eight of these sensors is the limit.")
		}
		next.Probes = *q.Probes
	}
	// The pins have to be free before a sensor can have them.
	var needs []int
	if next.I2C && !was.Sensors.I2C {
		needs = append(needs, 2, 3)
	}
	if next.OneWire && !was.Sensors.OneWire {
		needs = append(needs, 4)
	}
	seen := map[int]bool{}
	for _, p := range next.Probes {
		if seen[p.Pin] || next.I2C && (p.Pin == 2 || p.Pin == 3) || next.OneWire && p.Pin == 4 {
			return nil, config.ErrInvalid("Two sensors can't share GPIO " + strconv.Itoa(p.Pin) + ".")
		}
		seen[p.Pin] = true
		if !slices.Contains(was.Sensors.Probes, p) {
			needs = append(needs, p.Pin)
		}
	}
	for _, n := range needs {
		if g, err := s.Pins.Get(n); err == nil && (g.Mode == "in" || g.Mode == "out") {
			return nil, config.ErrInvalid("GPIO " + strconv.Itoa(n) + " is in use. Set it to “Not used” on the Pins page first.")
		}
	}
	err := s.Store.Update(func(c *config.Config) error {
		c.Sensors.I2C, c.Sensors.OneWire, c.Sensors.Probes = next.I2C, next.OneWire, next.Probes
		return nil
	})
	if err == nil {
		s.Probes.Apply()
	}
	return nil, err
}

func (s *Server) lookForSensors(w http.ResponseWriter, r *http.Request) (any, error) {
	s.Probes.Apply()
	return nil, nil
}

func (s *Server) changeReading(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Name   *string
		Hidden *bool
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	if _, ok := s.Sensors.Day(id); !ok {
		return nil, config.ErrInvalid("That reading isn't here any more.")
	}
	return nil, s.Store.Update(func(c *config.Config) error {
		x := &c.Sensors
		if q.Name != nil {
			if x.Names == nil {
				x.Names = map[string]string{}
			}
			if n := strings.TrimSpace(*q.Name); n == "" {
				delete(x.Names, id)
			} else {
				x.Names[id] = n
			}
		}
		if q.Hidden != nil {
			x.Hidden = slices.DeleteFunc(x.Hidden, func(h string) bool { return h == id })
			if *q.Hidden {
				x.Hidden = append(x.Hidden, id)
			}
		}
		return nil
	})
}

func (s *Server) forgetReading(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.Sensors.Forget(id)
	return nil, s.Store.Update(func(c *config.Config) error {
		delete(c.Sensors.Names, id)
		c.Sensors.Hidden = slices.DeleteFunc(c.Sensors.Hidden, func(h string) bool { return h == id })
		return nil
	})
}

func (s *Server) readingHistory(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	day, ok := s.Sensors.Day(id)
	if !ok {
		return nil, problem{http.StatusNotFound, "That reading isn't here any more.", ""}
	}
	if r.URL.Query().Get("days") == "31" {
		month, _ := s.Sensors.Month(id)
		return map[string]any{"month": month}, nil
	}
	return map[string]any{"day": day}, nil
}

// readingFile is a month of a reading for a spreadsheet.
func (s *Server) readingFile(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	month, ok := s.Sensors.Month(id)
	if !ok {
		return nil, problem{http.StatusNotFound, "That reading isn't here any more.", ""}
	}
	name, unit := id, ""
	for _, x := range s.Sensors.List() {
		if x.ID == id {
			name, unit = x.Name, x.Unit
		}
	}
	c := s.Store.Get()
	if n := c.Sensors.Names[id]; n != "" {
		name = n
	}
	loc := time.UTC
	if s.Programs.Zone != nil {
		loc, _ = s.Programs.Zone()
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": config.Slug(name) + ".csv"}))
	f := csv.NewWriter(w)
	_ = f.Write([]string{"Hour", strings.TrimSpace(name + " " + unit), "Lowest", "Highest"})
	first := time.Now().Unix()/3600 - int64(len(month)-1)
	for i, x := range month {
		if x == nil {
			continue
		}
		n := func(v float32) string { return strconv.FormatFloat(float64(v), 'f', -1, 32) }
		_ = f.Write([]string{time.Unix((first+int64(i))*3600, 0).In(loc).Format("2006-01-02 15:04"), n(x[1]), n(x[0]), n(x[2])})
	}
	f.Flush()
	return nil, handled
}

func (s *Server) setMQTT(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		On       bool    `json:"on"`
		Host     string  `json:"host"`
		Port     int     `json:"port"`
		User     string  `json:"user"`
		Password *string `json:"password"` // absent leaves it as it is
		Topic    string  `json:"topic"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		pw := c.MQTT.Password
		if q.Password != nil {
			pw = *q.Password
		}
		if q.User == "" {
			pw = ""
		}
		c.MQTT = config.MQTT{On: q.On, Host: q.Host, Port: q.Port, User: strings.TrimSpace(q.User), Password: pw, Topic: q.Topic}
		return nil
	})
	if err == nil {
		s.MQTT.Apply()
	}
	return nil, err
}

// USB

func (s *Server) getUSB(w http.ResponseWriter, r *http.Request) (any, error) {
	return s.USB.Status(s.Store.Get().USB), nil
}

func (s *Server) setUSB(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Network  *bool   `json:"network"`
		Keyboard *bool   `json:"keyboard"`
		Layout   *string `json:"layout"`
		Drive    *string `json:"drive"`
		Image    *string `json:"image"`
		Here     *bool   `json:"here"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	was := s.Store.Get().USB
	next := was
	if q.Network != nil {
		next.NoNetwork = !*q.Network
	}
	if q.Keyboard != nil {
		next.Keyboard = *q.Keyboard
	}
	if q.Layout != nil {
		if !gadget.GoodLayout(*q.Layout) {
			return nil, config.ErrInvalid("Keyhole doesn't know that keyboard.")
		}
		next.Layout = *q.Layout
	}
	if q.Drive != nil {
		next.Drive = *q.Drive
	}
	if q.Image != nil {
		next.Image = *q.Image
	}
	if q.Here != nil {
		next.Here = *q.Here
	}
	if was.Here && !next.Here || next.Drive != "drive" {
		if err := s.USB.HandOver(); err != nil {
			return nil, err
		}
	}
	apply := func() error {
		if err := s.USB.Apply(next); err != nil {
			_ = s.USB.Apply(was)
			return err
		}
		return nil
	}
	// Changing the parts cuts the cable's network for a moment, and with it
	// this reply if that is how it travels.
	rewired := next.NoNetwork != was.NoNetwork || next.Keyboard != was.Keyboard || next.Drive != was.Drive
	if rewired {
		if err := s.Store.Update(func(c *config.Config) error { c.USB = next; return nil }); err != nil {
			return nil, err
		}
		later(func() {
			if err := apply(); err != nil {
				_ = s.Store.Update(func(c *config.Config) error { c.USB = was; return nil })
			}
		})
		return nil, nil
	}
	if err := apply(); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error { c.USB = next; return nil })
}

func (s *Server) makeDrive(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Size int64 }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	if err := s.USB.Create(q.Size); err != nil {
		return nil, err
	}
	next := s.Store.Get().USB
	next.Drive, next.Here = "drive", false
	if err := s.Store.Update(func(c *config.Config) error { c.USB = next; return nil }); err != nil {
		return nil, err
	}
	later(func() {
		if err := s.USB.Apply(next); err != nil {
			log.Printf("usb: %v", err)
		}
	})
	return nil, nil
}

func (s *Server) deleteDrive(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.USB.Delete(); err != nil {
		return nil, err
	}
	next := s.Store.Get().USB
	if next.Drive == "drive" {
		next.Drive = ""
	}
	next.Here = false
	if err := s.Store.Update(func(c *config.Config) error { c.USB = next; return nil }); err != nil {
		return nil, err
	}
	later(func() { _ = s.USB.Apply(next) })
	return nil, nil
}

func (s *Server) typeUSB(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Text, Keys string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	c := s.Store.Get().USB
	if q.Keys != "" {
		return nil, s.USB.Press(q.Keys, c)
	}
	return nil, s.USB.Type(q.Text, c)
}

// Apps

func (s *Server) getApps(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{"items": s.Apps.List(s.Store.Get().Apps)}, nil
}

func (s *Server) setApp(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		On       bool              `json:"on"`
		Settings map[string]string `json:"settings"` // absent leaves them as they are
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	a := s.Store.Get().Apps[id]
	if q.Settings != nil || q.On {
		typed := q.Settings
		if typed == nil {
			typed = a.Settings
		}
		var err error
		if a.Settings, err = s.Apps.Check(id, typed, a.Settings); err != nil {
			return nil, err
		}
	}
	a.On = q.On
	err := s.Store.Update(func(c *config.Config) error {
		if c.Apps == nil {
			c.Apps = map[string]config.App{}
		}
		c.Apps[id] = a
		return nil
	})
	if err == nil {
		s.Apps.Apply(s.Store.Get().Apps)
	}
	return nil, err
}

func (s *Server) appLog(w http.ResponseWriter, r *http.Request) (any, error) {
	t, err := s.Apps.Log(r.PathValue("id"))
	return map[string]string{"text": t}, err
}

func (s *Server) wipeApp(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	if err := s.Apps.Wipe(id); err != nil {
		return nil, err
	}
	return nil, s.Store.Update(func(c *config.Config) error { delete(c.Apps, id); return nil })
}

// extras is what the frame around every page shows about all of these.
func (s *Server) extras(c *config.Config, out map[string]any) {
	list := s.Sensors.List()
	fresh := 0
	for _, x := range list {
		if !x.Old {
			fresh++
		}
	}
	dev, trouble := s.Probes.Devices()
	bad := len(trouble)
	for _, d := range dev {
		if d.Error != "" {
			bad++
		}
	}
	mqtt, _ := s.MQTT.State()
	out["sensors"] = map[string]any{"total": len(list), "fresh": fresh, "bad": bad, "mqtt": mqtt}
	out["clockModule"] = s.Probes.ClockModule()
	on, up := s.Apps.Count(c.Apps)
	out["apps"] = map[string]int{"on": on, "running": up}
	out["tailnet"] = s.Tailnet.Glance()
	out["blocking"] = s.Blocker.Status()
	out["usb"] = s.USB.Status(c.USB)
	ssh, _ := s.SSH.Running()
	out["ssh"] = map[string]bool{"on": c.SSH, "running": ssh}
}

// checkExtras makes the newer parts of a restored backup safe to use.
func (s *Server) checkExtras(n *config.Config) error {
	keys := n.SSHKeys
	n.SSHKeys = nil
	for _, k := range keys[:min(len(keys), sshd.MaxKeys)] {
		p, err := sshd.Parse(k.Key)
		if err != nil {
			return err
		}
		p.Name = cut(k.Name, 60)
		n.SSHKeys = append(n.SSHKeys, p)
	}
	n.SSH = n.SSH && len(n.SSHKeys) > 0
	n.Tailnet.AuthKey = ""
	if !gadget.GoodLayout(n.USB.Layout) {
		n.USB.Layout = ""
	}
	n.USB.Here = false
	for id, a := range n.Apps {
		set, err := s.Apps.Check(id, a.Settings, a.Settings)
		if err != nil { // not in this version, or not like this
			delete(n.Apps, id)
			continue
		}
		a.Settings = set
		n.Apps[id] = a
	}
	pins := map[int]bool{}
	if n.Sensors.I2C {
		pins[2], pins[3] = true, true
	}
	if n.Sensors.OneWire {
		pins[4] = true
	}
	n.Sensors.Probes = slices.DeleteFunc(n.Sensors.Probes, func(p config.Probe) bool {
		if pins[p.Pin] || p.Pin < gpio.First || p.Pin > gpio.Last {
			return true
		}
		pins[p.Pin] = true
		return false
	})
	for k := range n.Pins {
		if pins[k] {
			delete(n.Pins, k)
		}
	}
	return nil
}

// applyExtras brings everything here in line with new settings.
func (s *Server) applyExtras() {
	c := s.Store.Get()
	s.SSH.Apply(c)
	s.Blocker.Set(c.BlockAds, c.AllowNames, c.BlockNames)
	s.Tailnet.Apply()
	s.Probes.Apply()
	s.MQTT.Apply()
	if err := s.USB.Apply(c.USB); err != nil {
		log.Printf("usb: %v", err)
	}
	s.Apps.Apply(c.Apps)
}
