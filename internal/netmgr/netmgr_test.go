package netmgr

import (
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"keyhole/internal/config"
)

const scanOut = `BSS aa:bb:cc:00:00:01(on wlan0) -- associated
	freq: 2437.0
	capability: ESS Privacy ShortSlotTime (0x0411)
	signal: -46.00 dBm
	SSID: Maple House
	RSN:	 * Version: 1
		 * Group cipher: CCMP
		 * Pairwise ciphers: CCMP
		 * Authentication suites: PSK SAE
BSS aa:bb:cc:00:00:02(on wlan0)
	freq: 5180
	capability: ESS Privacy (0x0011)
	signal: -70.00 dBm
	SSID: Maple House
	RSN:	 * Version: 1
		 * Authentication suites: PSK
BSS aa:bb:cc:00:00:03(on wlan0)
	freq: 2462
	capability: ESS (0x0001)
	signal: -71.50 dBm
	SSID: Caf\xc3\xa9 Guest
BSS aa:bb:cc:00:00:04(on wlan0)
	freq: 2412
	capability: ESS Privacy (0x0011)
	signal: -50.00 dBm
	SSID: OnlyWPA3
	RSN:	 * Version: 1
		 * Authentication suites: SAE
BSS aa:bb:cc:00:00:05(on wlan0)
	freq: 2412
	signal: -20.00 dBm
	SSID: \x00\x00\x00
BSS aa:bb:cc:00:00:06(on wlan0)
	freq: 2412
	capability: ESS Privacy (0x0011)
	signal: -30.00 dBm
	SSID: OldWEP
BSS aa:bb:cc:00:00:07(on wlan0)
	freq: 2412
	signal: -90.00 dBm
	SSID: bad\x0aname
`

func TestParseScan(t *testing.T) {
	n := parseScan(scanOut)
	got := ""
	for _, x := range n {
		got += x.SSID + "|" + x.Lock + "\n"
	}
	if got != "OldWEP|unsupported\nMaple House|password\nOnlyWPA3|unsupported\nCafé Guest|open\n" {
		t.Error(got)
	}
	if m := find(n, "Maple House"); m == nil || m.Channel != 6 || m.Signal != -46 {
		t.Errorf("should pick the strongest: %+v", m)
	}
}

func TestReachable(t *testing.T) {
	nets := []Network{{SSID: "a", Channel: 6}, {SSID: "b", Channel: 36}}
	if n, _ := reachable(nets, "a"); n == nil {
		t.Error("a is in reach")
	}
	for name, why := range map[string]string{"b": "5 GHz", "c": "Not in range"} {
		if n, note := reachable(nets, name); n != nil || !strings.Contains(note, why) {
			t.Errorf("%s: %v %q", name, n, note)
		}
	}
}

func TestRecent(t *testing.T) {
	nets := []Network{{SSID: "a", Channel: 6}}
	for _, c := range []struct {
		age  time.Duration
		home string
		want bool
	}{{5 * time.Second, "gone", true}, {30 * time.Second, "a", true}, {30 * time.Second, "", true}, {30 * time.Second, "gone", false}, {2 * time.Minute, "a", false}} {
		if got := recent(nets, c.age, c.home); got != c.want {
			t.Errorf("%v %q: %v", c.age, c.home, got)
		}
	}
}

func TestQuietChannel(t *testing.T) {
	if c := quietChannel(nil); c != 6 {
		t.Error(c)
	}
	if c := quietChannel([]Network{{Channel: 6, Signal: -40}, {Channel: 1, Signal: -50}, {Channel: 11, Signal: -80}, {Channel: 36, Signal: -10}}); c != 11 {
		t.Error(c)
	}
}

func TestStation(t *testing.T) {
	mac, signal := parseStation("5E:22:10:aa:01:9f\nflags=[AUTH][ASSOC][AUTHORIZED]\naid=1\nrx_packets=12\nsignal=-44\nconnected_time=35\n")
	if mac != "5e:22:10:aa:01:9f" || signal != -44 {
		t.Error(mac, signal)
	}
	for _, s := range []string{"", "FAIL", "UNKNOWN COMMAND"} {
		if mac, _ := parseStation(s); mac != "" {
			t.Errorf("%q is not a device", s)
		}
	}
}

func TestRest(t *testing.T) {
	m := New(nil)
	m.w.dev, m.w.mode = "wlan0", solo
	if d := m.rest(); d != calm {
		t.Error("with nothing going on:", d)
	}
	m.seenAt.Store(time.Now().Unix())
	if d := m.rest(); d != watched {
		t.Error("with the page open:", d)
	}
	m.stir()
	if d := m.rest(); d != 2*time.Second {
		t.Error("after a change:", d)
	}
	select {
	case <-m.kick:
	default:
		t.Error("a change should be looked at right away")
	}
	m.w.mode = ""
	if d := m.rest(); d != time.Second {
		t.Error("without a hotspot:", d)
	}
}

func TestLinks(t *testing.T) {
	dir := t.TempDir()
	put := func(p, s string) {
		p = filepath.Join(dir, "devices", p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s+"\n"), 0o644)
	}
	os.MkdirAll(dir+"/net", 0o755)
	add := func(name, at string) {
		if err := os.Symlink("../devices/"+at+"/"+name, dir+"/net/"+name); err != nil {
			t.Fatal(err)
		}
	}
	put("virtual/lo/type", "772")
	put("usb2/eth0/type", "1")
	put("usb2/eth0/device/x", "")
	put("usb2/eth0/carrier", "1")
	put("usb1/wlan0/phy80211/index", "1") // an adapter, found first
	put("sdio/wlan1/phy80211/index", "0")
	put("sdio/ap0/phy80211/index", "0")
	put("dwc2/gadget.0/usb0/type", "1")
	put("dwc2/gadget.0/usb0/device/x", "")
	put("virtual/tailscale0/type", "65534")
	for name, at := range map[string]string{"lo": "virtual", "eth0": "usb2", "wlan0": "usb1", "wlan1": "sdio", "ap0": "sdio", "usb0": "dwc2/gadget.0", "tailscale0": "virtual"} {
		add(name, at)
	}
	all := readLinks(dir + "/net")
	if len(all) != 4 || all[1] != (link{name: "eth0", carrier: true}) {
		t.Errorf("%+v", all)
	}
	if w := findWifi(all); w != "wlan1" {
		t.Error("the radio is", w)
	}
	if w := findWifi(all[:2]); w != "" {
		t.Error("made up a radio:", w)
	}
}

func TestMatters(t *testing.T) {
	for line, want := range map[string]bool{"wlan0: AP-DISABLED": true, "wlan0: AP-ENABLED": false, "wlan0: AP-STA-CONNECTED 5e:22:10:aa:01:9f": false,
		"wlan0: CTRL-EVENT-DISCONNECTED bssid=5e:22:10:aa:01:9f reason=3": true, "wlan0: CTRL-EVENT-SCAN-RESULTS": false} {
		if matters(line) != want {
			t.Error(line)
		}
	}
}

func TestRules(t *testing.T) {
	closed := rules(ruleset{uplinks: []string{"wlan0"}, own: []string{"ap0", "usb0"}})
	if !strings.Contains(closed, `iifname { "wlan0" } jump joined`) || !strings.Contains(closed, "\t\tdrop\n") || strings.Contains(closed, "masquerade") {
		t.Error(closed)
	}
	sharing := rules(ruleset{uplinks: []string{"wlan0"}, own: []string{"ap0"}, share: true, allowLAN: true})
	if strings.Contains(sharing, "joined") || !strings.Contains(sharing, `iifname { "ap0" } oifname { "wlan0" } accept`) || !strings.Contains(sharing, "policy drop") {
		t.Error(sharing)
	}
	if alone := rules(ruleset{own: []string{"wlan0"}, share: true}); strings.Contains(alone, "masquerade") || strings.Contains(alone, "joined") {
		t.Error(alone)
	}
	tail := rules(ruleset{uplinks: []string{"wlan0"}, own: []string{"ap0"}, tailnet: tailnetIface})
	if !strings.Contains(tail, `iifname { "ap0" } oifname { "tailscale0" } accept`) || !strings.Contains(tail, `oifname { "tailscale0" } masquerade`) || !strings.Contains(tail, `iifname { "wlan0" } jump joined`) {
		t.Error("sharing only the tailnet must not share the internet:", tail)
	}
	if strings.Contains(tail, `iifname "tailscale0" oifname`) || strings.Contains(tail, "100.64.0.0/10") {
		t.Error("using the tailnet must not let it in:", tail)
	}
	gate := rules(ruleset{uplinks: []string{"wlan0"}, own: []string{"ap0"}, gate: tailnetIface})
	if !strings.Contains(gate, `iifname "tailscale0" oifname { "ap0", "wlan0" } accept`) || !strings.Contains(gate, `ip saddr 100.64.0.0/10 oifname { "ap0", "wlan0" } masquerade`) ||
		strings.Contains(gate, `iifname { "ap0" }`) || !strings.Contains(gate, "jump joined") || !strings.Contains(gate, "policy drop") {
		t.Error("letting the tailnet through must open nothing else:", gate)
	}
}

type fakeTailnet struct{ addr netip.Addr }

func (f fakeTailnet) Address() netip.Addr { return f.addr }
func (f fakeTailnet) Lookup(n string) netip.Addr {
	return map[string]netip.Addr{"nas.tail1.ts.net": netip.MustParseAddr("100.64.0.9"), "me.tail1.ts.net": f.addr}[n]
}

func TestTailnetVisitors(t *testing.T) {
	def, _ := config.FirstStart(nil, "BEEF")
	st, _, _ := config.Open(filepath.Join(t.TempDir(), "c.json"), def)
	m := New(st)
	m.HasRadio = true
	me := netip.MustParseAddr("100.64.0.3")
	m.Tailnet = fakeTailnet{me}
	from := netip.MustParseAddr("100.64.0.9")
	if !m.Allowed(from, me) {
		t.Error("the tailnet should get in")
	}
	// An ordinary network can use the same numbers.
	if m.Allowed(from, netip.MustParseAddr("100.64.0.77")) || m.Allowed(from, netip.Addr{}) {
		t.Error("let in somebody who isn't on the tailnet")
	}
	m.Tailnet = fakeTailnet{}
	if m.Allowed(from, me) || m.Allowed(from, netip.Addr{}) {
		t.Error("let the tailnet in while it is off")
	}
	m.Tailnet = fakeTailnet{me}
	if m.lookup("nas.tail1.ts.net").IsValid() || m.lookup("me.tail1.ts.net") != me {
		t.Error("names of other computers are only for when the tailnet is shared")
	}
	st.Update(func(c *config.Config) error { c.Tailnet.Share = true; return nil })
	if m.lookup("nas.tail1.ts.net") != from || m.lookup("example.com").IsValid() {
		t.Error("shared names")
	}
}

func TestConfs(t *testing.T) {
	c := config.Config{Country: "GB", Hotspot: config.Hotspot{SSID: `x" y`}}
	h := hostapdConf(&c, "ap0", 6, "KEY")
	if !strings.Contains(h, "ssid2=782220790"[:12]) || !strings.Contains(h, "country_code=GB") || !strings.Contains(h, "wpa=2\n") {
		t.Error(h)
	}
	if s := supplicantConf(&config.Home{SSID: "a"}, "", 0); !strings.Contains(s, "key_mgmt=NONE") || strings.Contains(s, "country") || strings.Contains(s, "freq") {
		t.Error(s)
	}
	if s := supplicantConf(&config.Home{SSID: "a\nb", PSK: "k"}, "US", 11); !strings.HasPrefix(s, "initial_freq_list=2462\n") || !strings.Contains(s, "ssid=610a62\n") || !strings.Contains(s, "\tpsk=k\n") {
		t.Error(s)
	}
}

// The channel of the home network is remembered, for as long as there is one.
func TestHomeChannel(t *testing.T) {
	m := &Manager{Memo: filepath.Join(t.TempDir(), "home-channel")}
	w := &wifi{m: m, chan_: 11}
	w.note("Maple House")
	if b, err := os.ReadFile(m.Memo); err != nil || string(b) != `{"ssid":"Maple House","channel":11}` {
		t.Fatalf("noted %q, %v", b, err)
	}
	if err := os.Remove(m.Memo); err != nil {
		t.Fatal(err)
	}
	w.note("Maple House")
	if _, err := os.Stat(m.Memo); err == nil {
		t.Error("the same thing was written twice")
	}
	w.chan_ = 6
	w.note("Maple House")
	w.forget()
	if _, err := os.Stat(m.Memo); err == nil || w.noted != (memo{}) {
		t.Error("a forgotten network is still named in the file")
	}
}

func TestWhoMayVisit(t *testing.T) {
	def, _ := config.FirstStart(nil, "BEEF")
	st, _, err := config.Open(filepath.Join(t.TempDir(), "c.json"), def)
	if err != nil {
		t.Fatal(err)
	}
	m := New(st)
	m.HasRadio = true
	ok := func(a string) bool { return m.Allowed(netip.MustParseAddr(a), apAddr) }
	if !ok("10.55.0.40") || !ok("10.55.1.9") || !ok("127.0.0.1") || !ok("::ffff:10.55.0.40") {
		t.Error("own networks must always get in")
	}
	if ok("192.168.1.5") || ok("10.55.2.1") || ok("8.8.8.8") {
		t.Error("joined networks must not get in by default")
	}
	st.Update(func(c *config.Config) error { c.AllowLAN = true; return nil })
	if !ok("192.168.1.5") {
		t.Error("allowed networks should get in")
	}
}

func TestLease(t *testing.T) {
	l := parseLease("ip=192.168.1.62\nrouter=192.168.1.1\ndns=192.168.1.1 junk fe80::1 1.1.1.1\n")
	if l == nil || l.IP != "192.168.1.62" || strings.Join(l.DNS, ",") != "192.168.1.1,1.1.1.1" {
		t.Errorf("%+v", l)
	}
	if parseLease("") != nil || parseLease("ip=nope") != nil {
		t.Error("junk lease")
	}
}

func TestParseTime(t *testing.T) {
	req, r := make([]byte, 48), make([]byte, 48)
	binary.BigEndian.PutUint64(req[40:], 99)
	r[0], r[1] = 0x24, 2
	binary.BigEndian.PutUint64(r[24:], 99)
	want := time.Date(2026, 12, 24, 12, 0, 0, 500e6, time.UTC)
	binary.BigEndian.PutUint32(r[40:], uint32(want.Unix()+2208988800))
	binary.BigEndian.PutUint32(r[44:], 1<<31)
	got, err := parseTime(req, r, 0)
	if err != nil || !got.Equal(want) {
		t.Error(got, err)
	}
	r[31]++
	if _, err := parseTime(req, r, 0); err == nil {
		t.Error("accepted a reply to a different question")
	}
}
