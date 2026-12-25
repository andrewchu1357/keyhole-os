package netmgr

import (
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Network is a Wi-Fi network in range.
type Network struct {
	SSID    string `json:"ssid"`
	Signal  int    `json:"signal"` // dBm
	Channel int    `json:"channel"`
	Lock    string `json:"lock"` // "open", "password" or "unsupported"
}

// scan lists the networks iface can hear. whileAP scans without taking a
// running hotspot down, where the driver allows it.
// name, if any, is also asked for directly: a hidden network only answers to
// its own name. Without channels it looks at all of them, which takes seconds.
func scan(iface string, whileAP bool, name string, channels ...int) ([]Network, error) {
	args := []string{"dev", iface, "scan"}
	for i, ch := range channels {
		if i == 0 {
			args = append(args, "freq")
		}
		args = append(args, strconv.Itoa(freqOf(ch)))
	}
	if whileAP {
		args = append(args, "ap-force")
	}
	if name != "" {
		args = append(args, "ssid", "", name)
	}
	out, err := run("iw", args...)
	if err != nil {
		return nil, err
	}
	return parseScan(out), nil
}

func parseScan(out string) []Network {
	var all []Network
	var cur *Network
	var privacy, rsn, wpa, psk, sae, enterprise bool
	flush := func() {
		if cur == nil {
			return
		}
		switch {
		case !privacy && !rsn && !wpa:
			cur.Lock = "open"
		case (rsn || wpa) && psk:
			cur.Lock = "password"
		default: // WEP, WPA3-only and company logins
			cur.Lock = "unsupported"
		}
		_ = sae
		_ = enterprise
		if cur.SSID != "" && cur.Channel > 0 {
			all = append(all, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "BSS ") {
			flush()
			cur = &Network{Signal: -100}
			privacy, rsn, wpa, psk, sae, enterprise = false, false, false, false, false, false
			continue
		}
		if cur == nil {
			continue
		}
		t := strings.TrimSpace(line)
		k, v, _ := strings.Cut(t, ":")
		v = strings.TrimSpace(v)
		switch {
		case k == "freq":
			f, _ := strconv.ParseFloat(v, 64)
			cur.Channel = channelOf(int(f))
		case k == "signal":
			f, _ := strconv.ParseFloat(strings.TrimSuffix(v, " dBm"), 64)
			cur.Signal = int(math.Round(f))
		case strings.HasPrefix(line, "\tSSID:"):
			cur.SSID = unescape(strings.TrimPrefix(strings.TrimPrefix(line, "\tSSID:"), " "))
		case k == "capability":
			privacy = strings.Contains(v, "Privacy")
		case k == "RSN":
			rsn = true
		case k == "WPA":
			wpa = true
		case k == "* Authentication suites":
			for _, s := range strings.Fields(v) {
				switch {
				case s == "PSK" || s == "PSK/SHA-256" || s == "FT/PSK":
					psk = true
				case strings.Contains(s, "SAE"):
					sae = true
				case strings.Contains(s, "802.1X"):
					enterprise = true
				}
			}
		}
	}
	flush()

	// Several access points can share one name. Show the strongest.
	best := map[string]Network{}
	for _, n := range all {
		if b, ok := best[n.SSID]; !ok || n.Signal > b.Signal {
			best[n.SSID] = n
		}
	}
	list := make([]Network, 0, len(best))
	for _, n := range best {
		list = append(list, n)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Signal != list[j].Signal {
			return list[i].Signal > list[j].Signal
		}
		return list[i].SSID < list[j].SSID
	})
	return list
}

// unescape undoes iw's \xNN escaping. Names that aren't text, or are blank
// (hidden networks), come back empty and are left out of the list.
func unescape(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b = append(b, byte(n))
				i += 3
				continue
			}
		}
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '\\' {
			i++
		}
		b = append(b, s[i])
	}
	if !utf8.Valid(b) || strings.Trim(string(b), "\x00 ") == "" {
		return ""
	}
	for _, r := range string(b) {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return string(b)
}

func channelOf(freq int) int {
	switch {
	case freq == 2484:
		return 14
	case freq >= 2412 && freq <= 2472:
		return (freq - 2407) / 5
	case freq >= 5000 && freq < 5900:
		return (freq - 5000) / 5
	}
	return 0
}

// freqOf is the opposite, for the channels a Pi Zero has. 0 means none of them.
func freqOf(channel int) int {
	switch {
	case channel >= 1 && channel <= 13:
		return 2407 + 5*channel
	case channel == 14:
		return 2484
	}
	return 0
}

func find(nets []Network, ssid string) *Network {
	for i := range nets {
		if nets[i].SSID == ssid {
			return &nets[i]
		}
	}
	return nil
}

// quietChannel picks whichever of 1, 6 and 11 has the least competition.
// Channels closer than five apart overlap.
func quietChannel(nets []Network) int {
	best, bestLoad := 6, math.Inf(1)
	for _, ch := range []int{6, 1, 11} {
		load := 0.0
		for _, n := range nets {
			d := n.Channel - ch
			if d < 0 {
				d = -d
			}
			if n.Channel > 14 || d >= 5 {
				continue
			}
			load += math.Pow(10, float64(n.Signal+100)/20) * float64(5-d) / 5
		}
		if load < bestLoad {
			best, bestLoad = ch, load
		}
	}
	return best
}

// stations lists the devices on the hotspot, with how well it hears each.
func stations(iface string) map[string]int {
	list := map[string]int{}
	c, err := openCtrl("/run/hostapd/" + iface)
	if err != nil {
		return list
	}
	defer c.close()
	for ask := "STA-FIRST"; ; {
		s, err := c.ask(ask)
		mac, signal := parseStation(s)
		if _, again := list[mac]; err != nil || mac == "" || again {
			return list
		}
		list[mac] = signal
		ask = "STA-NEXT " + mac
	}
}

// parseStation reads what hostapd says about a device: its address on the
// first line, then what it knows.
func parseStation(s string) (mac string, signal int) {
	mac, rest, _ := strings.Cut(s, "\n")
	if a, err := net.ParseMAC(mac); err != nil || len(a) != 6 {
		return "", 0
	}
	signal, _ = strconv.Atoi(fields(rest)["signal"])
	return strings.ToLower(mac), signal
}
