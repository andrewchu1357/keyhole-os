package netmgr

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"keyhole/internal/auth"
	"keyhole/internal/config"
)

// The Wi-Fi radio on a Pi Zero can run a hotspot and join a network at the
// same time, but only on one channel, and that combination is harder on the
// chip's firmware. So:
//
//   - "solo": just the hotspot, on the main interface. Used when there is no
//     home network to join, or the chip can't manage both.
//   - "joint": the hotspot on a second virtual interface, with the main one
//     free to look for the home network and join it.
//
// Keyhole's own network is always on. In joint, looking for the home network,
// failing to join it, losing it or forgetting it never touches the hotspot.
// Only one thing there does: when the home network is on another channel, the
// hotspot has to restart on that one, which takes a second or two.
//
// Whatever else goes wrong, the way back is the solo hotspot, because that is
// the only door into a machine with no screen.
const (
	solo  = "solo"
	joint = "joint"

	jointAP = "ap0"

	joinLimit = 50 * time.Second // to join a network we could see
	lostLimit = 3 * time.Minute  // before giving up on one we had joined
	maxWait   = 2 * time.Minute  // between looks for a missing home network
	soloWait  = 10 * time.Minute // before trying joint again after the chip refused it
)

type wifi struct {
	m      *Manager
	dev    string // main interface, usually wlan0
	driver string // its kernel module, remembered so it can be reloaded
	mode   string // "", solo or joint
	ap     string // interface the hotspot is on
	chan_  int
	key    string // hotspot settings the running setup was built from
	home   string // and the home network's

	hostapd, supp, dhcpc *proc
	lan                  *lan
	events               <-chan string
	stopEvents           func()

	upSince time.Time
	fails   int
	retryAt time.Time
	crashes []time.Time
	missing time.Time // when the hardware was last found absent
	reloads int

	homeBad    bool // the password was refused; wait for a new one, or a while
	badWait    time.Duration
	homeWait   time.Duration
	homeNext   time.Time
	soloTill   time.Time // the hotspot runs alone until then
	refusals   int       // times in a row the chip wouldn't do joint
	deaf       int       // times in a row that looking around failed
	joinedOnce bool
	awaySince  time.Time // when the current attempt or outage began
	signalAt   time.Time
	noted      memo // what is in the memo file
}

func hotspotKey(c *config.Config) string {
	return fmt.Sprintf("%q %q %d %q", c.Hotspot.SSID, c.Hotspot.Password, c.Hotspot.Channel, c.Country)
}

func homeKey(c *config.Config) string {
	if c.Home == nil {
		return ""
	}
	return fmt.Sprintf("%q %q", c.Home.SSID, c.Home.PSK)
}

// findWifi returns the first Wi-Fi interface, preferring the built-in radio.
func findWifi(all []link) string {
	best := -1
	for i, l := range all {
		if l.radio && l.name != jointAP && (best < 0 || l.phy < all[best].phy || l.phy == all[best].phy && l.name < all[best].name) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return all[best].name
}

// step looks at how things are and does the next useful thing.
func (w *wifi) step(cfg *config.Config) {
	dev := findWifi(w.m.links())
	if dev == "" {
		w.absent()
		return
	}
	if dev != w.dev {
		w.dev = dev
		if p, err := filepath.EvalSymlinks("/sys/class/net/" + dev + "/device/driver/module"); err == nil {
			w.driver = filepath.Base(p)
		}
		log.Printf("wifi: using %s (%s)", dev, w.driver)
	}
	w.missing = time.Time{}
	w.m.set(func(s *Status) { s.Wifi.Present = true })

	if w.m.crashed.Swap(false) {
		w.noteCrash(cfg)
		w.down()
		w.reload()
		return
	}
	key, home := hotspotKey(cfg), homeKey(cfg)
	if home != w.home {
		if w.home != "" { // it is another one now, or none
			w.forget()
		}
		w.home = home
		w.homeBad, w.badWait, w.homeWait, w.homeNext = false, 0, 0, time.Time{}
		w.refusals, w.soloTill, w.joinedOnce, w.awaySince = 0, time.Time{}, false, time.Time{}
		w.stopHome()
		w.nameHome(cfg)
		if w.mode == solo && cfg.Home != nil && key == w.key {
			w.rebuild(cfg) // the hotspot has to change interface, this once
			return
		}
	}
	if key != w.key {
		// New settings deserve a clean slate.
		w.key, w.fails, w.retryAt = key, 0, time.Time{}
		w.homeWait, w.homeNext, w.refusals, w.soloTill = 0, time.Time{}, 0, time.Time{}
		w.homeBad, w.badWait, w.joinedOnce = false, 0, false
		w.rebuild(cfg)
		return
	}
	if w.mode == "" {
		if time.Now().After(w.retryAt) {
			w.up(cfg)
		}
		return
	}
	if why := w.broken(); why != "" {
		log.Printf("wifi: hotspot failed: %s", why)
		w.failed(cfg)
		return
	}
	if w.fails > 0 && time.Since(w.upSince) > 2*time.Minute {
		w.fails = 0
	}
	w.tendHome(cfg)
}

// absent handles there being no Wi-Fi hardware. That is normal on the plain
// Pi Zero; on the W models it means the chip didn't start, so nudge it.
func (w *wifi) absent() {
	if w.mode != "" {
		log.Print("wifi: hardware disappeared")
		w.down()
	}
	w.m.set(func(s *Status) {
		s.Wifi.Present = w.m.HasRadio
		s.Wifi.Hotspot, s.Wifi.HotspotNote = "off", ""
		if w.m.HasRadio {
			s.Wifi.Hotspot, s.Wifi.HotspotNote = "trouble", "The Wi-Fi chip isn't responding."
		}
	})
	if !w.m.HasRadio && w.driver == "" {
		return
	}
	now := time.Now()
	if w.missing.IsZero() {
		w.missing = now
		return
	}
	if now.Sub(w.missing) > 25*time.Second && w.reloads < 5 {
		w.missing = now
		w.reload()
	}
}

func (w *wifi) noteCrash(cfg *config.Config) {
	now := time.Now()
	w.crashes = append(w.crashes, now)
	recent := w.crashes[:0]
	for _, t := range w.crashes {
		if now.Sub(t) < 20*time.Minute {
			recent = append(recent, t)
		}
	}
	w.crashes = recent
	log.Printf("wifi: the chip's firmware crashed (%d in the last 20 minutes)", len(recent))
	w.m.set(func(s *Status) { s.Wifi.ChipResets++ })
	if len(recent) >= 3 && cfg.Home != nil {
		w.soloTill = now.Add(30 * time.Minute)
		w.m.set(func(s *Status) {
			s.Wifi.Home = "resting"
			s.Wifi.HomeNote = "The Wi-Fi chip kept crashing while joined to this network, so Keyhole is running only its own hotspot for half an hour."
		})
	}
}

// reload restarts the Wi-Fi driver, which also resets the chip.
func (w *wifi) reload() {
	drv := w.driver
	if drv == "" {
		drv = "brcmfmac"
	}
	if strings.HasPrefix(drv, "mac80211_hwsim") {
		return // the simulator used in tests can't be reloaded
	}
	w.reloads++
	log.Printf("wifi: restarting the %s driver", drv)
	for _, sub := range []string{"_wcc", "_cyw", "_bca"} {
		quiet("rmmod", drv+sub)
	}
	quiet("rmmod", drv)
	w.m.pause(time.Second)
	if _, err := run("modprobe", drv); err != nil {
		log.Printf("wifi: %v", err)
	}
	for i := 0; i < 40 && findWifi(readLinks(netDir)) == ""; i++ {
		w.m.pause(500 * time.Millisecond)
	}
	w.retryAt = time.Time{}
}

// failed counts a failure and takes stronger measures as they add up.
func (w *wifi) failed(cfg *config.Config) {
	w.fails++
	w.down()
	w.m.set(func(s *Status) {
		s.Wifi.Hotspot, s.Wifi.HotspotNote = "trouble", "The hotspot stopped. Keyhole is restarting it."
	})
	w.retryAt = time.Now().Add(time.Duration(min(w.fails*2, 20)) * time.Second)
	if cfg.Home != nil && w.fails > 1 && !time.Now().Before(w.soloTill) { // once can be bad luck
		w.away(cfg, "failed", "The hotspot had trouble, so Keyhole is getting that working first.")
		w.soloTill = time.Now().Add(time.Duration(min(w.fails, 10)) * time.Minute)
	}
	if w.fails%2 == 0 {
		w.reload()
	}
	if w.fails >= 8 && w.m.uptime() > 30*time.Minute && !w.m.otherDoor() {
		w.m.Restart("the hotspot can't be brought back")
	}
}

// broken checks the hotspot is really on the air.
func (w *wifi) broken() string {
	if !w.hostapd.running() {
		return "hostapd exited"
	}
	if _, err := os.Stat("/sys/class/net/" + w.ap); err != nil {
		return "its interface disappeared"
	}
	var why string
	for i := 0; i < 3; i++ {
		s, err := askOnce("/run/hostapd/"+w.ap, "STATUS")
		if err == nil {
			st := fields(s)["state"]
			if st == "ENABLED" {
				return ""
			}
			why = "state is " + st
		} else {
			why = err.Error()
		}
		w.m.pause(700 * time.Millisecond)
	}
	return why
}

// down stops everything and returns the radio to a neutral state.
func (w *wifi) down() {
	w.stopHome()
	if w.lan != nil {
		w.lan.stop()
		w.lan = nil
	}
	w.hostapd.stop()
	w.hostapd = nil
	if _, err := os.Stat("/sys/class/net/" + jointAP); err == nil {
		quiet("iw", "dev", jointAP, "del")
	}
	if w.dev != "" {
		if _, err := os.Stat("/sys/class/net/" + w.dev); err == nil {
			quiet("ip", "addr", "flush", "dev", w.dev)
			quiet("ip", "link", "set", "dev", w.dev, "down")
			quiet("iw", "dev", w.dev, "set", "type", "managed")
		}
	}
	w.mode, w.ap, w.awaySince = "", "", time.Time{}
}

// nameHome starts the page off with a clean account of the home network.
func (w *wifi) nameHome(cfg *config.Config) {
	w.m.set(func(s *Status) {
		s.Wifi.Home, s.Wifi.HomeNote, s.Wifi.HomeSSID = "", "", ""
		if cfg.Home != nil {
			s.Wifi.Home, s.Wifi.HomeSSID = "joining", cfg.Home.SSID
		}
	})
}

// hear lists the networks in range without taking the hotspot down.
func (w *wifi) hear(cfg *config.Config) ([]Network, error) {
	iface, asAP, name := w.dev, false, ""
	if w.mode == solo {
		iface, asAP = w.ap, true
	} else {
		quiet("ip", "link", "set", "dev", w.dev, "up") // wpa_supplicant leaves it down
	}
	if cfg.Home != nil {
		name = cfg.Home.SSID
	}
	nets, err := scan(iface, asAP, name)
	if err == nil {
		w.m.setNetworks(nets)
	}
	return nets, err
}

// rebuild replaces a working hotspot. It looks around first, while the old one
// is still on the air, so that there is less to do in between.
func (w *wifi) rebuild(cfg *config.Config) {
	if w.mode != "" {
		if _, err := w.hear(cfg); err != nil {
			log.Printf("wifi: %v", err)
		}
	}
	w.up(cfg)
}

// recent reports whether an earlier look around will still do.
func recent(nets []Network, age time.Duration, home string) bool {
	return age < 10*time.Second || age < time.Minute && (home == "" || find(nets, home) != nil)
}

// up builds the hotspot, and starts joining the home network when it's in range.
func (w *wifi) up(cfg *config.Config) {
	w.down()
	w.m.set(func(s *Status) {
		s.Wifi.Hotspot, s.Wifi.HotspotNote = "starting", ""
		if cfg.Home == nil {
			s.Wifi.Home, s.Wifi.HomeNote, s.Wifi.HomeSSID = "", "", ""
		} else {
			s.Wifi.HomeSSID = cfg.Home.SSID
		}
	})
	quiet("rfkill", "unblock", "all")
	if cfg.Country != "" {
		if _, err := run("iw", "reg", "set", cfg.Country); err != nil {
			log.Printf("wifi: %v", err)
		}
	}
	if _, err := run("ip", "link", "set", "dev", w.dev, "up"); err != nil {
		log.Printf("wifi: %v", err)
	}
	home := ""
	if cfg.Home != nil {
		home = cfg.Home.SSID
	}
	// What was heard a moment ago will do: every second here is one without a hotspot.
	nets, at := w.m.networks()
	var err error
	if !recent(nets, time.Since(at), home) {
		nets, err = w.firstLook(cfg, home)
	}
	if err != nil { // often just "busy" right after the driver loads
		w.m.pause(1500 * time.Millisecond)
		nets, err = scan(w.dev, false, home)
	}
	if err != nil {
		log.Printf("wifi: %v", err)
		nets, _ = w.m.networks()
	} else {
		w.m.setNetworks(nets)
	}

	ch := cfg.Hotspot.Channel
	if ch == 0 {
		ch = quietChannel(nets)
	}
	if cfg.Home != nil && !time.Now().Before(w.soloTill) {
		target, problem := reachable(nets, home)
		if target != nil {
			ch = target.Channel
		}
		if err := w.startJoint(cfg, ch); err != nil {
			log.Printf("wifi: hotspot and home network together: %v", err)
			w.down()
			quiet("ip", "link", "set", "dev", w.dev, "up")
			w.refusals++
			w.away(cfg, "failed", "The Wi-Fi chip couldn't run the hotspot and join this network at once. Keyhole will try again.")
			// Each try interrupts the hotspot, so make them rare.
			w.soloTill = time.Now().Add(soloWait << min(w.refusals-1, 4))
		} else {
			w.refusals = 0
			switch {
			case time.Now().Before(w.homeNext): // not its turn yet
			case target != nil:
				w.join(cfg, target.Channel)
			default:
				w.away(cfg, "not-found", problem)
			}
		}
	}
	if w.mode == "" {
		if err := w.startAP(cfg, w.dev, ch); err != nil {
			log.Printf("wifi: hotspot: %v", err)
			w.failed(cfg)
			return
		}
		w.mode = solo
	}
	w.upSince = time.Now()
}

// memo is what a file remembers of the home network until the next start.
type memo struct {
	SSID    string `json:"ssid"`
	Channel int    `json:"channel"`
}

// firstLook is for when there is no hotspot yet. A look at all channels takes
// two or three seconds on a Pi Zero, but the home network is nearly always
// where it was last time, and without one only the three channels to choose
// from matter.
func (w *wifi) firstLook(cfg *config.Config, home string) ([]Network, error) {
	if w.noted.SSID == "" && w.m.Memo != "" {
		b, _ := os.ReadFile(w.m.Memo)
		_ = json.Unmarshal(b, &w.noted)
	}
	switch {
	case !cfg.Claimed(): // whoever sets it up wants to see everything
	case cfg.Home == nil:
		if nets, err := scan(w.dev, false, "", 1, 6, 11); err == nil {
			return nets, nil
		}
	case w.noted.SSID == home && w.noted.Channel >= 1 && w.noted.Channel <= 13:
		for range 2 { // one look takes a tenth of a second, and can miss it
			nets, err := scan(w.dev, false, home, w.noted.Channel)
			if n := find(nets, home); err == nil && n != nil && n.Signal >= -67 { // when it is weak, there may be a nearer one elsewhere
				return nets, nil
			}
		}
	}
	return scan(w.dev, false, home)
}

// note writes down where the home network is, if that is news.
func (w *wifi) note(home string) {
	now := memo{home, w.chan_}
	if w.m.Memo == "" || w.noted == now {
		return
	}
	w.noted = now
	b, _ := json.Marshal(now)
	if err := config.WriteFile(w.m.Memo, b, 0o600); err != nil {
		log.Printf("wifi: %v", err)
	}
}

// forget removes that note, since it names the network.
func (w *wifi) forget() {
	w.noted = memo{}
	if w.m.Memo != "" {
		os.Remove(w.m.Memo)
	}
}

// reachable finds a network Keyhole can join, or says why it can't.
func reachable(nets []Network, ssid string) (*Network, string) {
	n := find(nets, ssid)
	if n == nil {
		return nil, "Not in range right now. Keyhole keeps looking. Pi Zeros can only see 2.4 GHz networks."
	}
	if n.Channel > 14 {
		return nil, "Only its 5 GHz signal is in range, and Pi Zeros can only use 2.4 GHz."
	}
	return n, ""
}

// startJoint puts the hotspot on its own interface, leaving the main one free.
func (w *wifi) startJoint(cfg *config.Config, channel int) error {
	if _, err := run("iw", "dev", w.dev, "interface", "add", jointAP, "type", "__ap"); err != nil {
		return err
	}
	if err := w.startAP(cfg, jointAP, channel); err != nil {
		return err
	}
	w.mode = joint
	return nil
}

// look checks whether the home network is there and starts joining it. The
// hotspot stays up, unless it has to follow to another channel.
func (w *wifi) look(cfg *config.Config) {
	nets, err := w.hear(cfg)
	if err != nil {
		log.Printf("wifi: %v", err)
		if w.deaf++; w.deaf < 3 {
			w.homeNext = time.Now().Add(20 * time.Second)
			return
		}
		// Let wpa_supplicant do the looking. If the network turns out to be on
		// another channel, tendHome moves the hotspot there.
		w.deaf = 0
		w.join(cfg, 0)
		return
	}
	w.deaf = 0
	n, problem := reachable(nets, cfg.Home.SSID)
	if n == nil {
		w.away(cfg, "not-found", problem)
		return
	}
	if n.Channel != w.chan_ && !w.move(cfg, n.Channel) {
		return
	}
	w.join(cfg, n.Channel)
}

// join starts connecting to the home network, which was heard on that channel
// (0 if nobody knows). tendHome sees it through.
func (w *wifi) join(cfg *config.Config, channel int) {
	log.Printf("wifi: trying home network %q", cfg.Home.SSID)
	w.joinedOnce, w.awaySince = false, time.Now()
	w.m.set(func(s *Status) { s.Wifi.Home, s.Wifi.HomeNote = "joining", "" })
	if err := w.startSupplicant(cfg, channel); err != nil {
		log.Printf("wifi: %v", err)
		w.giveUp(cfg, "Keyhole couldn't start joining this network. It will try again.")
	}
}

// giveUp stops trying for a while. The hotspot isn't involved.
func (w *wifi) giveUp(cfg *config.Config, note string) {
	w.stopHome()
	w.joinedOnce, w.awaySince = false, time.Time{}
	w.away(cfg, "failed", note)
}

// move restarts the hotspot on another channel. The radio only has one.
func (w *wifi) move(cfg *config.Config, channel int) bool {
	log.Printf("wifi: home network is on channel %d, moving the hotspot there", channel)
	w.hostapd.stop()
	if err := w.startAP(cfg, w.ap, channel); err != nil {
		log.Printf("wifi: hotspot: %v", err)
		w.failed(cfg)
		return false
	}
	return true
}

func (w *wifi) startAP(cfg *config.Config, iface string, channel int) error {
	key, err := auth.WifiKey(cfg.Hotspot.SSID, cfg.Hotspot.Password)
	if err != nil {
		return err
	}
	conf := hostapdConf(cfg, iface, channel, key)
	path, err := writeSecret("hostapd.conf", conf)
	if err != nil {
		return err
	}
	w.ap, w.chan_ = iface, channel
	if w.hostapd, err = w.m.start("hostapd", path); err != nil {
		return err
	}
	sock := "/run/hostapd/" + iface
	err = errors.New("it didn't start in time")
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); w.m.pause(200 * time.Millisecond) {
		if !w.hostapd.running() {
			err = errors.New("hostapd wouldn't start")
			break
		}
		if s, e := askOnce(sock, "STATUS"); e == nil {
			f := fields(s)
			if f["state"] == "ENABLED" {
				if n, _ := strconv.Atoi(f["channel"]); n > 0 {
					w.chan_ = n
				}
				err = nil
				break
			}
			if f["state"] == "DISABLED" {
				err = errors.New("the driver refused to start it")
				break
			}
		}
	}
	if err != nil {
		w.hostapd.stop()
		return err
	}
	quiet("iw", "dev", iface, "set", "power_save", "off")
	if w.lan == nil {
		w.lan = w.m.startLAN(iface, apAddr, w.m.apDHCP)
	}
	log.Printf("wifi: hotspot %q is on, channel %d, %s", cfg.Hotspot.SSID, w.chan_, iface)
	w.m.set(func(s *Status) {
		s.Wifi.Hotspot, s.Wifi.HotspotNote, s.Wifi.Channel, s.Wifi.Address = "on", "", w.chan_, apAddr.String()
	})
	return nil
}

func hostapdConf(cfg *config.Config, iface string, channel int, key string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "interface=%s\ndriver=nl80211\nctrl_interface=/run/hostapd\n", iface)
	fmt.Fprintf(&b, "ssid2=%s\nutf8_ssid=1\n", hex.EncodeToString([]byte(cfg.Hotspot.SSID)))
	if cfg.Country != "" {
		fmt.Fprintf(&b, "country_code=%s\nieee80211d=1\n", cfg.Country)
	}
	fmt.Fprintf(&b, "hw_mode=g\nchannel=%d\nieee80211n=1\nwmm_enabled=1\nauth_algs=1\n", channel)
	fmt.Fprintf(&b, "wpa=2\nwpa_key_mgmt=WPA-PSK\nrsn_pairwise=CCMP\nwpa_psk=%s\n", key)
	return b.String()
}

// supplicantConf has wpa_supplicant look on one channel first, and everywhere if
// the network isn't there after all. Looking everywhere takes seconds, in which
// the hotspot can hardly be heard, as there is only one radio.
func supplicantConf(home *config.Home, country string, channel int) string {
	var b strings.Builder
	if f := freqOf(channel); f > 0 {
		fmt.Fprintf(&b, "initial_freq_list=%d\n", f)
	}
	b.WriteString("ctrl_interface=/run/wpa_supplicant\nupdate_config=0\np2p_disabled=1\n")
	if country != "" {
		fmt.Fprintf(&b, "country=%s\n", country)
	}
	fmt.Fprintf(&b, "network={\n\tssid=%s\n\tscan_ssid=1\n", hex.EncodeToString([]byte(home.SSID)))
	if home.PSK == "" {
		b.WriteString("\tkey_mgmt=NONE\n")
	} else {
		fmt.Fprintf(&b, "\tkey_mgmt=WPA-PSK WPA-PSK-SHA256\n\tieee80211w=1\n\tpsk=%s\n", home.PSK)
	}
	b.WriteString("}\n")
	return b.String()
}

func (w *wifi) startSupplicant(cfg *config.Config, channel int) error {
	path, err := writeSecret("wpa.conf", supplicantConf(cfg.Home, cfg.Country, channel))
	if err != nil {
		return err
	}
	if w.supp, err = w.m.start("wpa_supplicant", "-Dnl80211", "-i"+w.dev, "-c"+path); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if ch, stop, err := follow("/run/wpa_supplicant/" + w.dev); err == nil {
			w.events, w.stopEvents = ch, stop
			quiet("iw", "dev", w.dev, "set", "power_save", "off")
			return nil
		}
		if !w.supp.running() {
			break
		}
		w.m.pause(200 * time.Millisecond)
	}
	w.stopHome()
	return errors.New("wpa_supplicant wouldn't start")
}

func (w *wifi) stopHome() {
	if w.stopEvents != nil {
		w.stopEvents()
		w.stopEvents, w.events = nil, nil
	}
	w.dhcpc.stop()
	w.supp.stop()
	w.dhcpc, w.supp = nil, nil
	if w.dev != "" {
		os.Remove(leasePath(w.dev))
		if w.mode == joint { // otherwise the hotspot lives here
			quiet("ip", "addr", "flush", "dev", w.dev)
		}
	}
	w.m.set(func(s *Status) { s.Wifi.HomeIP, s.Wifi.HomeSignal = "", 0 })
}

// refused stops trying a password for a while: ten minutes, then up to an hour.
func (w *wifi) refused(cfg *config.Config) {
	w.stopHome()
	w.joinedOnce, w.awaySince = false, time.Time{}
	w.badWait = min(max(w.badWait*2, 10*time.Minute), time.Hour)
	w.homeBad, w.homeNext = true, time.Now().Add(w.badWait)
	w.m.set(func(s *Status) {
		s.Wifi.Home, s.Wifi.HomeNote = "wrong-password", "That password wasn't accepted."
	})
}

// away records why the home network isn't in use and when to look again.
func (w *wifi) away(cfg *config.Config, state, note string) {
	w.homeWait = min(max(w.homeWait*2, 30*time.Second), maxWait)
	w.homeNext = time.Now().Add(w.homeWait)
	log.Printf("wifi: home network %q: %s; next look in %s", cfg.Home.SSID, state, w.homeWait)
	w.m.set(func(s *Status) { s.Wifi.Home, s.Wifi.HomeNote = state, note })
}

// tendHome looks after the connection to the home network.
func (w *wifi) tendHome(cfg *config.Config) {
	if cfg.Home == nil {
		return
	}
	// Weak signal and restarting routers can look like a wrong password, and
	// nobody may be around to type it again. So even that is tried again, later.
	if w.homeBad && time.Now().Before(w.homeNext) {
		return
	}
	w.homeBad = false
	if w.mode == solo {
		if time.Now().Before(w.homeNext) || time.Now().Before(w.soloTill) {
			return
		}
		// Look around without dropping anyone who is using the hotspot.
		nets, err := w.hear(cfg)
		if err == nil {
			if n, problem := reachable(nets, cfg.Home.SSID); n == nil {
				w.away(cfg, "not-found", problem)
				return
			}
		} else if w.m.wifiClients() > 0 {
			w.homeNext = time.Now().Add(time.Minute) // don't interrupt them
			return
		}
		w.up(cfg)
		return
	}
	if w.supp == nil { // between tries
		if !time.Now().Before(w.homeNext) {
			w.look(cfg)
		}
		return
	}

	for more := w.events != nil; more; {
		select {
		case e, ok := <-w.events:
			if !ok {
				w.events, more = nil, false
				break
			}
			if strings.Contains(e, "reason=WRONG_KEY") || strings.Contains(e, "pre-shared key may be incorrect") {
				log.Printf("wifi: home network %q refused the password", cfg.Home.SSID)
				w.refused(cfg)
				return
			}
		default:
			more = false
		}
	}

	st := map[string]string{}
	if w.supp.running() {
		if s, err := askOnce("/run/wpa_supplicant/"+w.dev, "STATUS"); err == nil {
			st = fields(s)
		}
	}
	if st["wpa_state"] != "COMPLETED" {
		if w.awaySince.IsZero() {
			w.awaySince = time.Now()
			w.m.set(func(s *Status) {
				s.Wifi.Home, s.Wifi.HomeNote = "joining", "The connection dropped. Rejoining."
			})
		}
		limit := joinLimit
		if w.joinedOnce {
			limit = lostLimit
		}
		if !w.supp.running() || time.Since(w.awaySince) > limit {
			note := "Keyhole can see this network but couldn't join it. A wrong password is the usual reason."
			if w.joinedOnce {
				note = "The connection was lost. Keyhole keeps trying to get back on."
			}
			w.giveUp(cfg, note)
		}
		return
	}

	if w.dhcpc == nil {
		log.Printf("wifi: joined %q", cfg.Home.SSID)
		os.Remove(leasePath(w.dev))
		os.Remove(clashPath(w.dev))
		p, err := w.m.startDHCPClient(w.dev, cfg.Hostname())
		if err != nil {
			log.Printf("wifi: %v", err)
		}
		w.dhcpc = p
	} else if !w.dhcpc.running() {
		w.dhcpc = nil // start it again next time round
		return
	}

	// The radio has one channel. If the router moved, the hotspot follows.
	if f, _ := strconv.Atoi(st["freq"]); f > 0 {
		if ch := channelOf(f); ch > 0 && ch <= 14 && ch != w.chan_ {
			if !w.move(cfg, ch) {
				return
			}
		}
	}

	l := readLease(w.dev)
	if l == nil && readTrim(clashPath(w.dev)) != "" {
		w.giveUp(cfg, "This network uses the same addresses as Keyhole's own, so the two can't be connected. That happens when it is the hotspot of another Keyhole.")
		return
	}
	if l == nil {
		if !w.awaySince.IsZero() && time.Since(w.awaySince) > joinLimit {
			w.m.set(func(s *Status) {
				s.Wifi.Home, s.Wifi.HomeNote = "joining", "Joined, but the router hasn't given Keyhole an address yet."
			})
		}
		return
	}
	if !w.awaySince.IsZero() || !w.joinedOnce {
		log.Printf("wifi: address on %q is %s", cfg.Home.SSID, l.IP)
	}
	w.joinedOnce, w.awaySince, w.homeWait, w.badWait = true, time.Time{}, 0, 0
	w.note(cfg.Home.SSID)
	w.m.set(func(s *Status) { s.Wifi.Home, s.Wifi.HomeNote, s.Wifi.HomeIP = "joined", "", l.IP })
	if time.Since(w.signalAt) > 15*time.Second {
		w.signalAt = time.Now()
		if s, err := askOnce("/run/wpa_supplicant/"+w.dev, "SIGNAL_POLL"); err == nil {
			if n, err := strconv.Atoi(fields(s)["RSSI"]); err == nil {
				w.m.set(func(s *Status) { s.Wifi.HomeSignal = n })
			}
		}
	}
}
