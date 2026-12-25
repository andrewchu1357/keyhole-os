// Package config holds everything Keyhole OS remembers between restarts.
package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// Hotspot is the Wi-Fi network Keyhole itself broadcasts.
type Hotspot struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
	Channel  int    `json:"channel"` // 0 picks the quietest channel
}

// Home is an existing Wi-Fi network Keyhole joins to reach the internet.
type Home struct {
	SSID string `json:"ssid"`
	PSK  string `json:"psk,omitempty"` // 64 hex digits; empty for an open network
}

// Program is a command Keyhole keeps running for the owner.
type Program struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	Autostart bool   `json:"autostart"` // same as When == "always"; what 0.1 read
	Admin     bool   `json:"admin"`

	When    string  `json:"when"`              // always, times, pin, reading or manual
	Every   int     `json:"every,omitempty"`   // times: minutes between runs, or...
	At      string  `json:"at,omitempty"`      // ...a time of day, "07:30"
	Days    []int   `json:"days,omitempty"`    // with At: 0 is Sunday; empty means every day
	Pin     int     `json:"pin,omitempty"`     // pin: which GPIO to watch
	Edge    string  `json:"edge,omitempty"`    // pin: run when it goes "high" or "low"; reading: "above" or "below"
	Reading string  `json:"reading,omitempty"` // reading: which one to watch
	Limit   float64 `json:"limit,omitempty"`   // reading: the value to pass
}

// Settle fills in When for programs saved by 0.1, and keeps Autostart true to
// it, so that going back to 0.1 still works.
func (p *Program) Settle() {
	if p.When == "" {
		p.When = "manual"
		if p.Autostart {
			p.When = "always"
		}
	}
	p.Autostart = p.When == "always"
}

// Pin is a header pin the owner has put to use.
type Pin struct {
	Mode string `json:"mode"` // "in" or "out"
	Pull string `json:"pull,omitempty"`
	High bool   `json:"high,omitempty"`
}

// SSHKey is the public key of a computer that may sign in over SSH.
type SSHKey struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// Tailnet is the owner's Tailscale network, for reaching Keyhole from anywhere.
type Tailnet struct {
	On      bool   `json:"on"`
	Server  string `json:"server,omitempty"`  // who runs it; empty for Tailscale itself
	AuthKey string `json:"authKey,omitempty"` // used once to join, then forgotten
	Share   bool   `json:"share,omitempty"`   // devices on Keyhole's own networks may use it too
	Routes  bool   `json:"routes,omitempty"`  // others on the tailnet may reach the networks Keyhole is on
	Exit    bool   `json:"exit,omitempty"`    // ...and go online through it
}

// MQTT is where readings are sent, such as a Home Assistant box.
type MQTT struct {
	On       bool   `json:"on"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"` // 0 means 1883
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Topic    string `json:"topic,omitempty"` // empty means keyhole
}

// Probe is a sensor on a pin of its own, which can't announce itself.
type Probe struct {
	Pin  int    `json:"pin"`
	Kind string `json:"kind"` // dht11 or dht22
}

// Sensors says where to look for readings, and what they are called.
type Sensors struct {
	I2C     bool              `json:"i2c,omitempty"`     // on pins 3 and 5
	OneWire bool              `json:"oneWire,omitempty"` // on pin 7
	Probes  []Probe           `json:"probes,omitempty"`
	Names   map[string]string `json:"names,omitempty"` // reading id to the owner's name for it
	Hidden  []string          `json:"hidden,omitempty"`
}

// USB is what the Pi looks like to a computer at the other end of the cable.
type USB struct {
	NoNetwork bool   `json:"noNetwork,omitempty"` // ignored on boards where the cable is the only way in
	Keyboard  bool   `json:"keyboard,omitempty"`
	Layout    string `json:"layout,omitempty"` // of the computer's keyboard; empty means US
	Drive     string `json:"drive,omitempty"`  // "", "drive" or "image"
	Image     string `json:"image,omitempty"`  // the disk image in Files to show
	Here      bool   `json:"here,omitempty"`   // Keyhole has the drive open, not the computer
}

// Notify is where messages for the owner go, as there is no screen.
type Notify struct {
	URL      string `json:"url,omitempty"`      // whoever knows it can read or send them; empty means nowhere
	Programs bool   `json:"programs,omitempty"` // tell when a program fails
	Board    bool   `json:"board,omitempty"`    // tell when the board is in trouble
}

// Machine is a computer that Keyhole can wake up.
type Machine struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
}

// App is an add-on the owner has switched on.
type App struct {
	On       bool              `json:"on"`
	Settings map[string]string `json:"settings,omitempty"`
}

// Config is the whole saved state.
type Config struct {
	Name          string      `json:"name"`
	Tag           string      `json:"tag"`
	Country       string      `json:"country"`
	OwnerHash     string      `json:"ownerHash"`
	Hotspot       Hotspot     `json:"hotspot"`
	Home          *Home       `json:"home,omitempty"`
	ShareInternet bool        `json:"shareInternet"`
	AllowLAN      bool        `json:"allowLAN"`
	LightOff      bool        `json:"lightOff"`
	Zone          string      `json:"zone"` // such as Europe/London; empty until a browser says
	Programs      []Program   `json:"programs"`
	Pins          map[int]Pin `json:"pins"`

	SSH        bool              `json:"ssh,omitempty"`
	SSHKeys    []SSHKey          `json:"sshKeys,omitempty"`
	BlockAds   bool              `json:"blockAds,omitempty"`
	AllowNames []string          `json:"allowNames,omitempty"` // never blocked
	BlockNames []string          `json:"blockNames,omitempty"` // always blocked
	Tailnet    Tailnet           `json:"tailnet"`
	Sensors    Sensors           `json:"sensors"`
	MQTT       MQTT              `json:"mqtt"`
	USB        USB               `json:"usb"`
	Apps       map[string]App    `json:"apps,omitempty"`
	Notify     Notify            `json:"notify"`
	Machines   []Machine         `json:"machines,omitempty"`
	Devices    map[string]string `json:"devices,omitempty"` // what the owner calls them, by network card
}

// CloseDoors turns off every way in and out that the last owner opened. It is
// for when the password has been reset: the next person starts from nothing.
func (c *Config) CloseDoors() {
	c.OwnerHash, c.Home, c.AllowLAN = "", nil, false
	c.SSH, c.SSHKeys, c.Tailnet, c.MQTT, c.USB = false, nil, Tailnet{}, MQTT{}, USB{}
	c.Notify, c.Machines, c.Devices = Notify{}, nil, nil
	for id, a := range c.Apps {
		a.On = false
		c.Apps[id] = a
	}
}

// Claimed reports whether setup has been finished by an owner.
func (c *Config) Claimed() bool { return c.OwnerHash != "" }

// Hostname is the network name derived from the device name.
func (c *Config) Hostname() string { return Slug(c.Name) }

// Slug turns "Attic Pi" into "attic-pi", falling back to "keyhole".
func Slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '\'' || r == '’':
		default:
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "keyhole"
	}
	return s
}

// Tags are the colours a device's name tag can have.
var Tags = []string{"green", "red", "blue", "amber", "plum", "slate"}

// ErrInvalid marks a mistake in what the person typed, safe to show them.
type ErrInvalid string

func (e ErrInvalid) Error() string { return string(e) }

func clean(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// CheckSSID validates a Wi-Fi network name.
func CheckSSID(s string) error {
	if s == "" {
		return ErrInvalid("Give the Wi-Fi network a name.")
	}
	if len(s) > 32 {
		return ErrInvalid("That Wi-Fi name is too long. 32 letters is the limit.")
	}
	if !clean(s) {
		return ErrInvalid("That Wi-Fi name has characters that can't be used.")
	}
	return nil
}

// CheckWifiPassword validates a WPA2 passphrase.
func CheckWifiPassword(s string) error {
	if len(s) < 8 {
		return ErrInvalid("Wi-Fi passwords need at least 8 characters.")
	}
	if len(s) > 63 {
		return ErrInvalid("Wi-Fi passwords can't be longer than 63 characters.")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return ErrInvalid("Wi-Fi passwords can only use plain letters, numbers and symbols.")
		}
	}
	return nil
}

// Validate checks the config is safe to act on.
func (c *Config) Validate() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return ErrInvalid("Give this Keyhole a name.")
	}
	if len(c.Name) > 32 || !clean(c.Name) {
		return ErrInvalid("That name can't be used. Keep it under 32 plain characters.")
	}
	if c.Country != "" {
		if len(c.Country) != 2 || c.Country[0] < 'A' || c.Country[0] > 'Z' || c.Country[1] < 'A' || c.Country[1] > 'Z' {
			return ErrInvalid("Pick a country from the list.")
		}
	}
	if err := CheckSSID(c.Hotspot.SSID); err != nil {
		return err
	}
	if err := CheckWifiPassword(c.Hotspot.Password); err != nil {
		return err
	}
	if c.Hotspot.Channel < 0 || c.Hotspot.Channel > 13 {
		return ErrInvalid("Pick a channel from 1 to 13, or automatic.")
	}
	if c.Home != nil {
		if err := CheckSSID(c.Home.SSID); err != nil {
			return err
		}
		if c.Home.SSID == c.Hotspot.SSID {
			return ErrInvalid("Your home network and Keyhole's own network need different names.")
		}
		if c.Home.PSK != "" {
			if b, err := hex.DecodeString(c.Home.PSK); err != nil || len(b) != 32 {
				return errors.New("home network key is malformed")
			}
		}
	}
	for i := range c.Programs {
		c.Programs[i].Settle()
	}
	if err := c.checkExtras(); err != nil {
		return err
	}
	ok := false
	for _, t := range Tags {
		ok = ok || t == c.Tag
	}
	if !ok {
		c.Tag = Tags[0]
	}
	return nil
}

var hostName = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]*[A-Za-z0-9_])?(\.[A-Za-z0-9_]([A-Za-z0-9_-]*[A-Za-z0-9_])?)*$`)

// GoodHost reports whether s could be a computer's name or address.
func GoodHost(s string) bool { return len(s) <= 253 && hostName.MatchString(s) }

// Names tidies a list of site names that somebody typed.
func Names(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, n := range list {
		n = strings.ToLower(strings.TrimSpace(n))
		if _, after, ok := strings.Cut(n, "://"); ok { // pasted from the address bar
			n = after
		}
		n, _, _ = strings.Cut(n, "/")
		n = strings.Trim(strings.TrimPrefix(n, "*."), ".")
		if n == "" || seen[n] {
			continue
		}
		if !GoodHost(n) || !strings.Contains(n, ".") {
			return nil, ErrInvalid(fmt.Sprintf("“%s” isn't the name of a site. Use names like example.com.", n))
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) > 500 {
		return nil, ErrInvalid("That's more names than Keyhole can keep. 500 is the limit.")
	}
	return out, nil
}

// checkExtras covers the parts that came after 0.3.
func (c *Config) checkExtras() error {
	var err error
	if c.AllowNames, err = Names(c.AllowNames); err != nil {
		return err
	}
	if c.BlockNames, err = Names(c.BlockNames); err != nil {
		return err
	}
	if s := c.Tailnet.Server; s != "" {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || !GoodHost(u.Hostname()) || u.User != nil {
			return ErrInvalid("The login server has to be an address like https://headscale.example.com.")
		}
	}
	if k := c.Tailnet.AuthKey; len(k) > 400 || strings.ContainsFunc(k, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrInvalid("That doesn't look like an auth key.")
	}
	m := &c.MQTT
	m.Host, m.Topic = strings.TrimSpace(m.Host), strings.Trim(strings.TrimSpace(m.Topic), "/")
	switch {
	case m.On && m.Host == "":
		return ErrInvalid("Type the address of the MQTT broker.")
	case m.Host != "" && !GoodHost(m.Host):
		return ErrInvalid("That broker address can't be used. Type only its name or number, without mqtt://.")
	case m.Port < 0 || m.Port > 65535:
		return ErrInvalid("That port number is too big.")
	case len(m.Topic) > 100 || strings.ContainsAny(m.Topic, "+#") || !clean(m.Topic):
		return ErrInvalid("A topic can't contain + or #.")
	case len(m.User) > 200 || len(m.Password) > 200:
		return ErrInvalid("That user name or password is too long.")
	}
	for _, p := range c.Sensors.Probes {
		if p.Pin < 2 || p.Pin > 27 || p.Kind != "dht11" && p.Kind != "dht22" {
			return ErrInvalid("Pick the sensor and the pin it is on.")
		}
	}
	for _, n := range c.Sensors.Names {
		if len(n) > 60 || !clean(n) {
			return ErrInvalid("That name is too long.")
		}
	}
	if d := c.USB.Drive; d != "" && d != "drive" && d != "image" {
		c.USB.Drive = ""
	}
	if s := c.Notify.URL; s != "" {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || !GoodHost(u.Hostname()) || len(s) > 500 || !clean(s) {
			return ErrInvalid("That has to be a whole address, such as https://ntfy.sh/my-topic.")
		}
	}
	if len(c.Machines) > 30 {
		return ErrInvalid("That's as many computers as Keyhole keeps. Remove one first.")
	}
	if len(c.Devices) > 200 {
		return ErrInvalid("That's as many devices as Keyhole keeps names for.")
	}
	for k, v := range c.Devices {
		if a, err := net.ParseMAC(k); err != nil || a.String() != k {
			return ErrInvalid("A network card's address looks like 3c:52:82:aa:bb:cc.")
		}
		if v == "" || len(v) > 60 || !clean(v) {
			return ErrInvalid("Give the device a short name.")
		}
	}
	for i := range c.Machines {
		m := &c.Machines[i]
		a, err := net.ParseMAC(strings.TrimSpace(m.MAC))
		if err != nil || len(a) != 6 || a[0]&1 != 0 {
			return ErrInvalid("A network card's address looks like 3c:52:82:aa:bb:cc.")
		}
		m.MAC = a.String()
		if m.Name = strings.TrimSpace(m.Name); m.Name == "" || len(m.Name) > 60 || !clean(m.Name) {
			return ErrInvalid("Give the computer a short name.")
		}
		for _, o := range c.Machines[:i] {
			if strings.EqualFold(o.Name, m.Name) {
				return ErrInvalid("There is already a computer with that name.")
			}
		}
	}
	return nil
}

func (c Config) clone() Config {
	d := c
	if c.Home != nil {
		h := *c.Home
		d.Home = &h
	}
	d.Programs = append([]Program(nil), c.Programs...)
	d.Pins = make(map[int]Pin, len(c.Pins))
	for k, v := range c.Pins {
		d.Pins[k] = v
	}
	d.SSHKeys = append([]SSHKey(nil), c.SSHKeys...)
	d.Machines = append([]Machine(nil), c.Machines...)
	d.Devices = maps.Clone(c.Devices)
	d.AllowNames = append([]string(nil), c.AllowNames...)
	d.BlockNames = append([]string(nil), c.BlockNames...)
	d.Sensors.Probes = append([]Probe(nil), c.Sensors.Probes...)
	d.Sensors.Hidden = append([]string(nil), c.Sensors.Hidden...)
	d.Sensors.Names = maps.Clone(c.Sensors.Names)
	if c.Apps != nil {
		d.Apps = make(map[string]App, len(c.Apps))
		for k, v := range c.Apps {
			v.Settings = maps.Clone(v.Settings)
			d.Apps[k] = v
		}
	}
	return d
}

// Store keeps a Config on disk, replacing the file atomically on each change.
type Store struct {
	path string
	mu   sync.Mutex
	cur  Config
}

// Open loads the config at path. If the main file is damaged it falls back to
// the previous copy, then to defaults. The returned note is non-empty when
// something had to be recovered.
func Open(path string, defaults Config) (s *Store, note string, err error) {
	s = &Store{path: path}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, "", err
	}
	read := func(p string) (Config, error) {
		c := defaults.clone()
		b, err := os.ReadFile(p)
		if err != nil {
			return c, err
		}
		if err := json.Unmarshal(b, &c); err != nil {
			return c, err
		}
		return c, c.Validate()
	}
	c, err := read(path)
	switch {
	case err == nil:
		s.cur = c
		return s, "", nil
	case errors.Is(err, os.ErrNotExist):
		if c, err2 := read(path + ".bak"); err2 == nil {
			s.cur = c
			return s, "settings file was missing; restored the previous copy", nil
		}
		s.cur = defaults.clone()
		return s, "", nil
	default:
		if c, err2 := read(path + ".bak"); err2 == nil {
			s.cur = c
			return s, fmt.Sprintf("settings file was damaged (%v); restored the previous copy", err), nil
		}
		s.cur = defaults.clone()
		return s, fmt.Sprintf("settings file was damaged (%v); starting fresh", err), nil
	}
}

// Get returns a copy of the current config.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur.clone()
}

// Update applies fn to a copy, validates it, saves it, and makes it current.
func (s *Store) Update(fn func(*Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cur.clone()
	if err := fn(&next); err != nil {
		return err
	}
	if err := next.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(s.path); err == nil && json.Valid(old) {
		_ = WriteFile(s.path+".bak", old, 0o600)
	}
	if err := WriteFile(s.path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("saving settings: %w", err)
	}
	s.cur = next
	return nil
}

// WriteFile replaces path so that a power cut leaves either the old contents
// or the new ones, never half of each.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
