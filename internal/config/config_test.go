package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Attic Pi": "attic-pi", "Andrew's  Shed!": "andrews-shed", "---": "keyhole", "日本": "keyhole",
		"A": "a", strings.Repeat("x", 32): strings.Repeat("x", 32),
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstStart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keyhole.txt")
	os.WriteFile(p, []byte("\ufeff# hi\r\nWIFI_NAME = My Shed\r\nwifi_password=short\r\ncountry=gb\r\n"), 0o600)
	c, notes := FirstStart(CardFile(p), "BEEF")
	if c.Hotspot.SSID != "My Shed" || c.Country != "GB" {
		t.Errorf("card settings not used: %+v", c)
	}
	if c.Hotspot.Password != "keyhole-setup" || len(notes) != 1 {
		t.Errorf("a bad password must fall back to the default: %+v %v", c, notes)
	}
	if err := c.Validate(); err != nil {
		t.Error(err)
	}
}

func TestValidateRejectsInjection(t *testing.T) {
	good, _ := FirstStart(nil, "BEEF")
	for name, f := range map[string]func(*Config){
		"newline in ssid":     func(c *Config) { c.Hotspot.SSID = "a\nwpa=0" },
		"newline in password": func(c *Config) { c.Hotspot.Password = "aaaaaaaa\nx=1" },
		"country":             func(c *Config) { c.Country = "G\n" },
		"long ssid":           func(c *Config) { c.Hotspot.SSID = strings.Repeat("é", 17) },
		"home key":            func(c *Config) { c.Home = &Home{SSID: "x", PSK: "zz"} },
		"home is hotspot":     func(c *Config) { c.Home = &Home{SSID: c.Hotspot.SSID} },
		"name":                func(c *Config) { c.Name = "a\x00b" },
	} {
		c := good.clone()
		f(&c)
		if c.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestStoreSurvivesDamage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s", "config.json")
	def, _ := FirstStart(nil, "BEEF")
	s, _, err := Open(p, def)
	if err != nil {
		t.Fatal(err)
	}
	set := func(n string) {
		if err := s.Update(func(c *Config) error { c.Name, c.OwnerHash = n, "h"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	set("One")
	set("Two")
	if err := s.Update(func(c *Config) error { c.Name = ""; return nil }); err == nil || s.Get().Name != "Two" {
		t.Error("a rejected change must not stick")
	}
	for _, damage := range []string{"", "{\"name\":", "\x00\x00\x00"} {
		os.WriteFile(p, []byte(damage), 0o600)
		s2, note, err := Open(p, def)
		if err != nil || note == "" {
			t.Fatalf("%q: note %q err %v", damage, note, err)
		}
		if c := s2.Get(); c.Name != "One" || !c.Claimed() {
			t.Errorf("%q: got %+v; losing the owner would open the device to anyone", damage, c)
		}
	}
	os.Remove(p)
	if s2, _, _ := Open(p, def); !func() bool { c := s2.Get(); return c.Claimed() }() {
		t.Error("missing file should restore the previous copy")
	}
}

func TestGetIsACopy(t *testing.T) {
	def, _ := FirstStart(nil, "BEEF")
	s, _, _ := Open(filepath.Join(t.TempDir(), "c"), def)
	c := s.Get()
	c.Pins[4] = Pin{Mode: "out"}
	if len(s.Get().Pins) != 0 {
		t.Error("callers can change the stored config")
	}
}
