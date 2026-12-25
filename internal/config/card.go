package config

import (
	"os"
	"strings"
)

// CardFile reads keyhole.txt, the plain "name = value" file on the part of the
// SD card any computer can open. It lets someone choose the first-start Wi-Fi
// name and password before the Pi has ever been switched on.
func CardFile(path string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if err != nil || len(b) > 64<<10 {
		return out
	}
	text := strings.TrimPrefix(string(b), "\ufeff") // Notepad adds this
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if v = strings.TrimSpace(v); v != "" {
			out[strings.ToLower(strings.TrimSpace(k))] = v
		}
	}
	return out
}

// FirstStart builds the config used before anyone has claimed the device.
// Anything unusable in the card file is ignored rather than leaving the
// device without a working network.
func FirstStart(card map[string]string, idSuffix string) (Config, []string) {
	var notes []string
	c := Config{
		Name: "Keyhole", Tag: Tags[0],
		Hotspot: Hotspot{SSID: "Keyhole-" + idSuffix, Password: "keyhole-setup"},
		Pins:    map[int]Pin{},
	}
	if v := card["wifi_name"]; v != "" {
		if err := CheckSSID(v); err == nil {
			c.Hotspot.SSID = v
		} else {
			notes = append(notes, "keyhole.txt wifi_name ignored: "+err.Error())
		}
	}
	if v := card["wifi_password"]; v != "" {
		if err := CheckWifiPassword(v); err == nil {
			c.Hotspot.Password = v
		} else {
			notes = append(notes, "keyhole.txt wifi_password ignored: "+err.Error())
		}
	}
	if v := strings.ToUpper(card["country"]); v != "" {
		t := c
		t.Country = v
		if err := t.Validate(); err == nil {
			c.Country = v
		} else {
			notes = append(notes, "keyhole.txt country ignored: use a two-letter code such as GB or US")
		}
	}
	return c, notes
}
