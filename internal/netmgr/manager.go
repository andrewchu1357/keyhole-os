// Package netmgr runs every network connection a Keyhole has: its own
// hotspot, the USB cable, the home Wi-Fi it joins, and wired adapters.
package netmgr

import (
	"context"
	"errors"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"keyhole/internal/config"
	"keyhole/internal/gadget"
	"keyhole/internal/logbuf"
	"keyhole/internal/netsrv"
)

var (
	apAddr  = netip.MustParseAddr("10.55.0.1")
	usbAddr = netip.MustParseAddr("10.55.1.1")
)

// WifiStatus describes the radio.
type WifiStatus struct {
	Present     bool      `json:"present"`
	Hotspot     string    `json:"hotspot"` // on, starting, off, trouble
	HotspotNote string    `json:"hotspotNote"`
	Channel     int       `json:"channel"`
	Address     string    `json:"address"`
	Home        string    `json:"home"` // "", joining, joined, not-found, wrong-password, failed, resting
	HomeNote    string    `json:"homeNote"`
	HomeSSID    string    `json:"homeSsid"`
	HomeIP      string    `json:"homeIp"`
	HomeSignal  int       `json:"homeSignal"`
	ChipResets  int       `json:"chipResets"`
	Networks    []Network `json:"networks"`
	ScanAge     int       `json:"scanAge"` // seconds; -1 if never
}

// USBStatus describes the USB cable connection.
type USBStatus struct {
	Present   bool   `json:"present"`
	Connected bool   `json:"connected"`
	Address   string `json:"address"`
}

// WiredStatus describes an Ethernet adapter.
type WiredStatus struct {
	Iface     string `json:"iface"`
	Connected bool   `json:"connected"`
	IP        string `json:"ip"`
}

// Client is a device using one of Keyhole's networks.
type Client struct {
	Name   string `json:"name"`
	IP     string `json:"ip"`
	MAC    string `json:"mac"`
	Via    string `json:"via"` // wifi or usb
	Signal int    `json:"signal"`
}

// Status is the state of everything, for the web page.
type Status struct {
	Wifi    WifiStatus    `json:"wifi"`
	USB     USBStatus     `json:"usb"`
	Wired   []WiredStatus `json:"wired"`
	Online  bool          `json:"online"`
	Clients []Client      `json:"clients"`
}

// Manager owns all network state. Run does the work; other methods are safe
// to call from anywhere.
type Manager struct {
	Store    *config.Store
	Serial   string
	HasRadio bool                 // the board has Wi-Fi built in
	Restart  func(why string)     // last resort when there is no way in
	Trouble  func(why string)     // leave a report on the SD card
	SetClock func(time.Time) bool // called with internet time
	Port     *gadget.Port         // the USB data port
	Memo     string               // a file for where the home network was last
	Blocker  *netsrv.Blocker      // names to refuse
	Tailnet  Tailnet              // nil without Tailscale
	Filter   func() string        // an app that checks lookups, if one is on
	Looked   func()               // called after each look at how everything is, and when something changes during a long one
	Moved    func()               // called when a network was joined or left

	mu      sync.Mutex
	st      Status
	scanned time.Time

	kick    chan struct{}
	doing   config.Config // the settings that the step under way began with
	again   bool          // they have changed since
	scans   chan chan error
	crashed atomic.Bool

	w       wifi
	fw      firewall
	apDHCP  *netsrv.DHCP
	usbDHCP *netsrv.DHCP
	usbIf   string
	usbLAN  *lan
	wired   map[string]*proc
	resolv  string
	started time.Time
	told    bool
	seenAt  atomic.Int64  // when the page last asked for status
	stirred atomic.Int64  // when something last changed
	routers chan struct{} // the name servers changed

	linkList   []link
	linksAt    time.Time
	linksKnown atomic.Bool // linkList is still right
	linksHeard atomic.Bool // the kernel says when it isn't

	polled time.Time
}

// Tailnet is what the network needs to know about Tailscale.
type Tailnet interface {
	Address() netip.Addr // of this device there; not valid when it is off
	Lookup(name string) netip.Addr
}

// New prepares a manager. Set the exported fields before calling Run.
func New(store *config.Store) *Manager {
	m := &Manager{Store: store, kick: make(chan struct{}, 1), scans: make(chan chan error), routers: make(chan struct{}, 1), wired: map[string]*proc{}, started: time.Now()}
	m.w.m = m
	m.apDHCP = netsrv.NewDHCP(apAddr, func() bool { return true })
	// Over USB, only offer to be the route to the internet when there is one.
	// Otherwise plugging in a Pi could cut a computer off from its own Wi-Fi.
	m.usbDHCP = netsrv.NewDHCP(usbAddr, func() bool { return len(m.upstream()) > 0 })
	m.st.Wifi.ScanAge = -1
	return m
}

func (m *Manager) set(f func(*Status)) {
	m.mu.Lock()
	f(&m.st)
	m.mu.Unlock()
}

// Status returns a snapshot.
func (m *Manager) Status() Status {
	if now := time.Now().Unix(); now-m.seenAt.Swap(now) > 20 { // someone just opened the page
		m.Apply()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Wifi.Networks = append([]Network{}, m.st.Wifi.Networks...)
	s.Wired = append([]WiredStatus{}, m.st.Wired...)
	s.Clients = append([]Client{}, m.st.Clients...)
	if !m.scanned.IsZero() {
		s.Wifi.ScanAge = int(time.Since(m.scanned).Seconds())
	}
	return s
}

func (m *Manager) networks() ([]Network, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Network(nil), m.st.Wifi.Networks...), m.scanned
}

func (m *Manager) setNetworks(n []Network) {
	own := m.Store.Get().Hotspot.SSID
	n = slices.DeleteFunc(slices.Clone(n), func(x Network) bool { return x.SSID == own })
	m.mu.Lock()
	m.st.Wifi.Networks, m.scanned = n, time.Now()
	m.mu.Unlock()
}

// Apply tells the manager the settings changed.
func (m *Manager) Apply() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// ErrScan means the driver can't look around while the hotspot is on.
var ErrScan = errors.New("can't scan right now")

// Scan refreshes the list of nearby networks.
func (m *Manager) Scan(ctx context.Context) error {
	r := make(chan error, 1)
	select {
	case m.scans <- r:
	case <-ctx.Done():
		return ErrScan
	}
	select {
	case err := <-r:
		return err
	case <-ctx.Done():
		return ErrScan
	}
}

func (m *Manager) doScan() error {
	if m.w.mode == "" {
		return ErrScan
	}
	cfg := m.Store.Get()
	if _, err := m.w.hear(&cfg); err != nil {
		log.Printf("wifi: %v", err)
		return ErrScan
	}
	return nil
}

func (m *Manager) uptime() time.Duration { return logbuf.Uptime() }

// otherDoor reports whether Keyhole can be reached without its hotspot.
func (m *Manager) otherDoor() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.USB.Connected {
		return true
	}
	return m.Store.Get().AllowLAN && slices.ContainsFunc(m.st.Wired, func(w WiredStatus) bool { return w.IP != "" })
}

// Reachable reports whether at least one way in is working.
func (m *Manager) Reachable() bool {
	m.mu.Lock()
	on := m.st.Wifi.Hotspot == "on" || m.st.USB.Present && !m.HasRadio
	m.mu.Unlock()
	return on || m.otherDoor() || m.openDoor()
}

// openDoor is true on hardware with no network of its own to offer, where a
// wired adapter is the only way in.
func (m *Manager) openDoor() bool { return !m.HasRadio && m.usbIf == "" && m.w.dev == "" }

// Allowed decides whether an address may use the web page. to is which of
// Keyhole's own addresses it asked.
func (m *Manager) Allowed(from, to netip.Addr) bool {
	from, to = from.Unmap(), to.Unmap()
	if from.IsLoopback() || same24(from, apAddr) || same24(from, usbAddr) {
		return true
	}
	// Tailnet addresses can also turn up on ordinary networks, but the firewall
	// doesn't let those reach this one.
	if m.Tailnet != nil && to.IsValid() && to == m.Tailnet.Address() {
		return true
	}
	return m.Store.Get().AllowLAN || m.openDoor()
}

// lookup finds names on the tailnet for devices on Keyhole's own networks.
func (m *Manager) lookup(name string) netip.Addr {
	if m.Tailnet == nil || !strings.HasSuffix(name, ".ts.net") && !m.Store.Get().Tailnet.Share {
		return netip.Addr{}
	}
	if a := m.Tailnet.Lookup(name); a.IsValid() && (m.Store.Get().Tailnet.Share || a == m.Tailnet.Address()) {
		return a
	}
	return netip.Addr{}
}

func same24(a, b netip.Addr) bool {
	p, _ := b.Prefix(24)
	return p.Contains(a)
}

func (m *Manager) isUs(name string) bool {
	c := m.Store.Get()
	h := c.Hostname()
	return name == h || name == h+".local" || name == "keyhole" || name == "keyhole.local"
}

// upstream lists DNS servers clients may use, or nothing when there is no
// internet connection to share.
func (m *Manager) upstream() []string {
	c := m.Store.Get()
	if !c.Claimed() || !c.ShareInternet {
		return nil
	}
	return m.resolvers()
}

func (m *Manager) resolvers() []string {
	var out []string
	files, _ := filepath.Glob(leasePath("*"))
	for _, f := range files {
		if l := parseLease(readTrim(f)); l != nil {
			for _, d := range l.DNS {
				if !slices.Contains(out, d) {
					out = append(out, d)
				}
			}
		}
	}
	return out
}

func (m *Manager) wifiClients() int { return len(stations(m.w.ap)) }

// lan is the set of services on one of Keyhole's own interfaces.
type lan struct {
	stops []func()
}

func (l *lan) stop() {
	for _, f := range l.stops {
		f()
	}
}

func (m *Manager) startLAN(iface string, self netip.Addr, d *netsrv.DHCP) *lan {
	l := &lan{}
	quiet("ip", "addr", "flush", "dev", iface)
	if _, err := run("ip", "addr", "add", self.String()+"/24", "broadcast", "+", "dev", iface); err != nil {
		log.Printf("%s: %v", iface, err)
	}
	if _, err := run("ip", "link", "set", "dev", iface, "up"); err != nil {
		log.Printf("%s: %v", iface, err)
	}
	add := func(what string, stop func(), err error) {
		if err != nil {
			log.Printf("%s: %s: %v", iface, what, err)
			return
		}
		l.stops = append(l.stops, stop)
	}
	s, err := d.Serve(iface)
	add("dhcp", s, err)
	dns := &netsrv.DNS{Self: self, IsUs: m.isUs, Upstream: m.upstream, Blocker: m.Blocker, Lookup: m.lookup, Filter: m.Filter}
	s, err = dns.Serve(iface)
	add("dns", s, err)
	s, err = m.mdns(self, true).Serve(iface)
	add("mdns", s, err)
	return l
}

func (m *Manager) mdns(self netip.Addr, ours bool) *netsrv.MDNS {
	return &netsrv.MDNS{Self: self, Names: func() []string {
		c := m.Store.Get()
		n := []string{c.Hostname()}
		if ours && n[0] != "keyhole" {
			n = append(n, "keyhole") // always works on its own networks
		}
		return n
	}}
}

// Run does everything until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	os.MkdirAll(runDir, 0o755)
	for _, n := range []string{"hostapd", "wpa_supplicant", "udhcpc"} { // left by a previous run
		quiet("killall", n)
	}
	old, _ := filepath.Glob(leasePath("*"))
	for _, f := range old {
		os.Remove(f)
	}
	go m.watchLinks(ctx)
	go m.watchTime(ctx)

	if m.usbIf = m.Port.Start(m.Store.Get().USB); m.usbIf != "" {
		m.usbLAN = m.startLAN(m.usbIf, usbAddr, m.usbDHCP)
		m.set(func(s *Status) { s.USB.Present, s.USB.Address = true, usbAddr.String() })
	}

	mdnsUp := map[string]func(){}
	for {
		cfg := m.Store.Get()
		m.doing, m.again = cfg, false
		// Close the door before any new uplink appears, not after.
		m.applyFirewall(&cfg)
		m.stepWired(&cfg)
		m.w.step(&cfg)
		m.applyFirewall(&cfg)
		m.stepUSB()
		m.stepClients()
		m.stepResolv()
		m.stepUplinkName(&cfg, mdnsUp)
		if !m.told && time.Since(m.started) > 3*time.Minute && !m.Reachable() {
			m.told = true
			m.Trouble("no way to reach this Keyhole after 3 minutes")
		}
		if m.Blocker != nil && m.online() && m.Blocker.Due() {
			go m.Blocker.Refresh(ctx)
		}
		if m.Looked != nil {
			m.Looked()
		}
		t := time.NewTimer(m.rest())
		select {
		case <-ctx.Done():
			m.w.down()
			for _, p := range m.wired {
				p.stop()
			}
			return
		case <-m.kick:
		case r := <-m.scans:
			r <- m.doScan()
		case <-t.C:
		}
		t.Stop()
	}
}

// pause waits in the middle of a slow step. A changed setting may open or close
// a door, and that shouldn't have to wait until the radio is done.
func (m *Manager) pause(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			return
		case <-m.kick:
			m.again = true // the step under way began with the old settings
			cfg := m.Store.Get()
			if cfg.Home == nil { // it may still be joining the one that was forgotten
				cfg.Home = m.doing.Home
			}
			m.applyFirewall(&cfg)
			if m.Looked != nil { // others may be waiting for the change as well
				m.Looked()
			}
		}
	}
}

func (m *Manager) applyFirewall(cfg *config.Config) {
	var up, own []string
	for i := range m.wired {
		up = append(up, i)
	}
	if m.usbIf != "" {
		own = append(own, m.usbIf)
	}
	switch {
	case m.w.dev != "" && (m.w.mode == joint || m.w.mode == "" && cfg.Home != nil):
		up = append(up, m.w.dev)
		own = append(own, jointAP)
	case m.w.dev != "":
		own = append(own, m.w.dev)
	}
	r := ruleset{uplinks: up, own: own, share: cfg.ShareInternet && cfg.Claimed(), allowLAN: cfg.AllowLAN || m.openDoor()}
	if m.Tailnet != nil && m.Tailnet.Address().IsValid() && cfg.Tailnet.Share {
		r.tailnet = tailnetIface
	}
	if m.Tailnet != nil && m.Tailnet.Address().IsValid() && (cfg.Tailnet.Routes || cfg.Tailnet.Exit) {
		r.gate = tailnetIface
	}
	m.fw.apply(r)
}

func (m *Manager) online() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.Online
}

func (m *Manager) setOnline(on bool) {
	m.mu.Lock()
	changed := m.st.Online != on
	m.st.Online = on
	m.mu.Unlock()
	if changed {
		m.Apply()
	}
}

func (m *Manager) stepUSB() {
	if m.usbIf == "" {
		return
	}
	on := readTrim("/sys/class/net/"+m.usbIf+"/carrier") == "1"
	network := m.Port.Networked()
	m.set(func(s *Status) { s.USB.Connected, s.USB.Present = on && network, network })
}

// stepWired runs a DHCP client on each Ethernet adapter that has a cable in.
func (m *Manager) stepWired(cfg *config.Config) {
	var list []WiredStatus
	seen := map[string]bool{}
	for _, l := range m.links() {
		name := l.name
		if l.radio || name == m.usbIf {
			continue
		}
		seen[name] = true
		if _, known := m.wired[name]; !known {
			log.Printf("wired: found %s", name)
			m.wired[name] = nil
			m.applyFirewall(cfg)
			quiet("ip", "link", "set", "dev", name, "up")
		}
		s := WiredStatus{Iface: name, Connected: l.carrier}
		p := m.wired[name]
		switch {
		case s.Connected && !p.running():
			np, err := m.startDHCPClient(name, cfg.Hostname())
			if err != nil {
				log.Printf("wired: %v", err)
			}
			m.wired[name] = np
		case !s.Connected && p.running():
			p.stop()
			os.Remove(leasePath(name))
		}
		if l := readLease(name); l != nil {
			s.IP = l.IP
		}
		list = append(list, s)
	}
	for name, p := range m.wired {
		if !seen[name] {
			p.stop()
			os.Remove(leasePath(name))
			delete(m.wired, name)
		}
	}
	m.set(func(s *Status) { s.Wired = list })
}

// stepClients refreshes who is connected, only while somebody is looking.
func (m *Manager) stepClients() {
	if time.Now().Unix()-m.seenAt.Load() > 20 || time.Since(m.polled) < 5*time.Second {
		return
	}
	m.polled = time.Now()
	var list []Client
	if m.w.ap != "" {
		st := stations(m.w.ap)
		for _, l := range m.apDHCP.Leases() {
			if signal, ok := st[l.MAC]; ok {
				list = append(list, Client{l.Name, l.IP, l.MAC, "wifi", signal})
			}
		}
	}
	m.mu.Lock()
	usb := m.st.USB.Connected
	m.mu.Unlock()
	if usb {
		for _, l := range m.usbDHCP.Leases() {
			list = append(list, Client{l.Name, l.IP, l.MAC, "usb", 0})
		}
	}
	m.set(func(s *Status) { s.Clients = list })
}

// stepResolv keeps the device's own name lookups pointed at the right place.
func (m *Manager) stepResolv() {
	var b strings.Builder
	for _, d := range m.resolvers() {
		b.WriteString("nameserver " + d + "\n")
	}
	if s := b.String(); s != m.resolv {
		m.resolv = s
		if err := os.WriteFile("/etc/resolv.conf", []byte(s), 0o644); err != nil {
			log.Printf("resolv.conf: %v", err)
		}
		select {
		case m.routers <- struct{}{}:
		default:
		}
		if m.Moved != nil {
			m.Moved()
		}
	}
}

// stepUplinkName answers to name.local on joined networks, when allowed there.
func (m *Manager) stepUplinkName(cfg *config.Config, up map[string]func()) {
	want := map[string]string{}
	if cfg.AllowLAN || m.openDoor() {
		files, _ := filepath.Glob(leasePath("*"))
		for _, f := range files {
			iface := strings.TrimPrefix(filepath.Base(f), "lease.")
			if l := readLease(iface); l != nil {
				want[iface+" "+l.IP] = iface
			}
		}
	}
	for k, stop := range up {
		if _, ok := want[k]; !ok {
			stop()
			delete(up, k)
		}
	}
	for k, iface := range want {
		if _, ok := up[k]; ok {
			continue
		}
		ip, err := netip.ParseAddr(strings.TrimPrefix(k, iface+" "))
		if err != nil {
			continue
		}
		stop, err := m.mdns(ip, false).Serve(iface)
		if err != nil {
			log.Printf("%s: mdns: %v", iface, err)
			stop = func() {}
		}
		up[k] = stop
	}
}

// watchTime sets the clock from the internet whenever there is a connection,
// and so finds out whether there is one.
func (m *Manager) watchTime(ctx context.Context) {
	fails := 0
	for {
		wait := time.Hour // until stepResolv finds that there is someone to ask
		if dns := m.resolvers(); len(dns) == 0 {
			fails = 0
			m.setOnline(false)
		} else if t, err := askTime(timeServers[fails%len(timeServers)], dns); err == nil {
			fails = 0
			wait = 10 * time.Minute
			m.setOnline(true)
			if m.SetClock(t) {
				log.Print("clock: set from the internet")
			}
		} else {
			fails++
			if fails > 1 {
				m.setOnline(false)
			}
			if fails == 5 {
				log.Printf("internet: joined a network, but can't get online: %v", err)
			}
			// Often just a connection that is still settling, so be quick at first.
			wait = time.Duration(min(max(3, (fails-5)*15), 300)) * time.Second
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			return
		case <-m.routers:
		case <-t.C:
		}
		t.Stop()
	}
}

// Near lists the networks this device is on, its own and those it has joined.
func (m *Manager) Near() []netip.Prefix {
	var out []netip.Prefix
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || i.Name == tailnetIface {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < 8 || p.Bits() > 30 {
				continue
			}
			if p = p.Masked(); !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return strings.Compare(a.String(), b.String()) })
	return out
}
