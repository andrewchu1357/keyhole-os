// Package tailnet connects Keyhole to the owner's Tailscale network, so its
// page can be opened from anywhere. Tailscale's own program does the work;
// this starts it, tells it what to do and reports how it is getting on.
package tailnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"keyhole/internal/config"
	"keyhole/internal/helper"
)

// Iface is the network interface it adds.
const Iface = "tailscale0"

// Peer is another device on the tailnet.
type Peer struct {
	Name    string `json:"name"`
	Host    string `json:"host"` // its full name
	Address string `json:"address"`
	OS      string `json:"os"`
	Online  bool   `json:"online"`
}

// Way is a network that others on the tailnet can reach through this device,
// once whoever runs the tailnet has agreed.
type Way struct {
	To       string `json:"to"` // such as 192.168.1.0/24, or internet
	Approved bool   `json:"approved"`
}

// Status describes the connection.
type Status struct {
	State   string `json:"state"` // off, starting, signin, approval, on or trouble
	URL     string `json:"url,omitempty"`
	Host    string `json:"host,omitempty"` // this device's full name there
	Address string `json:"address,omitempty"`
	Tailnet string `json:"tailnet,omitempty"`
	Note    string `json:"note,omitempty"`
	Expires int64  `json:"expires,omitempty"` // when to sign in again; seconds since 1970
	Peers   int    `json:"peers"`
	Ways    []Way  `json:"ways,omitempty"` // networks it offers to the others
}

// Net is the connection.
type Net struct {
	Dir     string // on the card: who this device is
	Socket  string
	Program string
	Store   *config.Store
	Changed func()                // called when the address or the state changes
	Near    func() []netip.Prefix // the networks this device is on

	h      helper.Helper
	client http.Client
	kick   chan struct{}
	once   sync.Once
	op     sync.Mutex // one thing at a time

	mu     sync.Mutex
	st     Status
	addr   netip.Addr
	peers  []Peer
	names  map[string]netip.Addr
	seen   time.Time // when the page last asked
	asked  time.Time // when signing in last began
	keyed  bool      // signing in with an auth key
	begun  time.Time // which run of the program has been told what to do
	told   prefs
	badKey string
	noise  string
}

func (n *Net) init() {
	n.once.Do(func() {
		n.h.Name = "tailscale"
		n.kick = make(chan struct{}, 1)
		n.st.State = "off"
		n.client = http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", n.Socket)
			}}}
	})
}

// Apply notices changed settings soon.
func (n *Net) Apply() {
	n.init()
	select {
	case n.kick <- struct{}{}:
	default:
	}
}

// Status reports how it is doing, to someone who is looking at just that.
func (n *Net) Status() Status {
	n.init()
	n.mu.Lock()
	defer n.mu.Unlock()
	if time.Since(n.seen) > 20*time.Second {
		n.Apply()
	}
	n.seen = time.Now()
	return n.st
}

// Glance is Status for those who show it among other things. It can be a
// minute old.
func (n *Net) Glance() Status {
	n.init()
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.st
}

// State is just the state, for those who only want to know that now and then.
func (n *Net) State() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.st.State
}

// Peers lists the other devices.
func (n *Net) Peers() []Peer {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Peer{}, n.peers...)
}

// Address is this device's address on the tailnet; not valid when it is off.
func (n *Net) Address() netip.Addr {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.addr
}

// Host is this device's full name there, or "".
func (n *Net) Host() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.st.Host
}

// Lookup finds another device's address by its full name.
func (n *Net) Lookup(name string) netip.Addr {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.names[name]
}

// Hosts is the same as lines for /etc/hosts.
func (n *Net) Hosts() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	var b strings.Builder
	for _, p := range n.peers {
		fmt.Fprintf(&b, "%s\t%s", p.Address, p.Host)
		if short, _, _ := strings.Cut(p.Host, "."); short != p.Host {
			b.WriteString(" " + short)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// prefs are the settings Keyhole gives Tailscale.
type prefs struct {
	ControlURL    string
	Hostname      string
	WantRunning   bool
	RouteAll      bool
	CorpDNS       bool // Keyhole answers names itself
	NetfilterMode int  // 0: Keyhole's own firewall is in charge

	AdvertiseRoutes []netip.Prefix
}

func (p prefs) same(o prefs) bool { return fmt.Sprint(p) == fmt.Sprint(o) }

func (p prefs) masked() map[string]any {
	return map[string]any{"ControlURL": p.ControlURL, "ControlURLSet": true, "Hostname": p.Hostname, "HostnameSet": true,
		"WantRunning": p.WantRunning, "WantRunningSet": true, "CorpDNS": p.CorpDNS, "CorpDNSSet": true,
		"NetfilterMode": p.NetfilterMode, "NetfilterModeSet": true, "AdvertiseRoutes": p.AdvertiseRoutes, "AdvertiseRoutesSet": true}
}

// TailscaleServer is who runs a tailnet unless the owner says otherwise.
const TailscaleServer = "https://controlplane.tailscale.com"

// everywhere is how a device offers the way to the internet.
var everywhere = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}

func (n *Net) want(c *config.Config) prefs {
	p := prefs{AdvertiseRoutes: []netip.Prefix{}, ControlURL: strings.TrimRight(c.Tailnet.Server, "/"), Hostname: c.Hostname(), WantRunning: true}
	if p.ControlURL == "" {
		p.ControlURL = TailscaleServer
	}
	if c.Tailnet.Routes && n.Near != nil {
		p.AdvertiseRoutes = append(p.AdvertiseRoutes, n.Near()...)
	}
	if c.Tailnet.Exit {
		p.AdvertiseRoutes = append(p.AdvertiseRoutes, everywhere...)
	}
	return p
}

// report is the part of Tailscale's own status that matters here.
type report struct {
	BackendState   string
	AuthURL        string
	TailscaleIPs   []netip.Addr
	Health         []string
	Self           *peerReport
	CurrentTailnet *struct{ Name string }
	Peer           map[string]*peerReport
}

type peerReport struct {
	HostName     string
	DNSName      string
	OS           string
	TailscaleIPs []netip.Addr
	Online       bool
	KeyExpiry    *time.Time
	AllowedIPs   []netip.Prefix
}

func (n *Net) call(method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, "http://local-tailscaled.sock/localapi/v0/"+path, r)
	if err != nil {
		return err
	}
	a, err := n.client.Do(q)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, 8<<20))
	if err != nil {
		return err
	}
	if a.StatusCode >= 300 {
		return fmt.Errorf("%s: %s", path, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Loop looks after the connection until ctx ends.
func (n *Net) Loop(ctx context.Context) {
	n.init()
	for {
		n.op.Lock()
		n.step()
		n.op.Unlock()
		n.mu.Lock()
		wait := time.Minute
		switch {
		case n.st.State == "off": // until it is switched on
			wait = time.Hour
		case n.st.State != "on" || time.Since(n.seen) < 20*time.Second:
			wait = 2 * time.Second
		}
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			n.h.Stop()
			return
		case <-n.kick:
		case <-time.After(wait):
		}
	}
}

func (n *Net) set(s Status, addr netip.Addr, peers []Peer) {
	n.mu.Lock()
	changed := n.st.State != s.State || n.addr != addr || n.st.Host != s.Host || !slices.Equal(n.peers, peers)
	s.Peers = len(peers)
	n.st, n.addr, n.peers = s, addr, peers
	n.names = make(map[string]netip.Addr, len(peers)+1)
	for _, p := range peers {
		if a, err := netip.ParseAddr(p.Address); err == nil {
			n.names[p.Host] = a
		}
	}
	if s.Host != "" {
		n.names[s.Host] = addr
	}
	n.mu.Unlock()
	if changed && n.Changed != nil {
		n.Changed()
	}
}

func (n *Net) step() {
	c := n.Store.Get()
	if !c.Tailnet.On || !c.Claimed() {
		if on, _, _, _ := n.h.State(); on {
			n.h.Stop()
			log.Print("tailscale: off")
		}
		n.begun, n.keyed, n.badKey = time.Time{}, false, ""
		n.set(Status{State: "off"}, netip.Addr{}, nil)
		return
	}
	os.MkdirAll(n.Dir, 0o700)
	os.MkdirAll(filepath.Dir(n.Socket), 0o700)
	n.h.Keep(helper.Cmd{Path: n.Program, Score: 100, Line: n.line,
		Env: []string{"GOMEMLIMIT=48MiB", "GOGC=40", "TS_NO_LOGS_NO_SUPPORT=true"},
		Args: []string{"--tun=" + Iface, "--statedir=" + n.Dir, "--state=" + filepath.Join(n.Dir, "tailscaled.state"),
			"--socket=" + n.Socket, "--port=41641", "--no-logs-no-support"}})
	_, running, since, note := n.h.State()
	if !running {
		n.set(Status{State: "trouble", Note: note}, netip.Addr{}, nil)
		return
	}
	var r report
	if err := n.call("GET", "status", nil, &r); err != nil {
		if time.Since(since) > 40*time.Second {
			n.set(Status{State: "trouble", Note: "Tailscale isn't answering."}, netip.Addr{}, nil)
			n.say("tailscale: " + err.Error())
		} else {
			n.set(Status{State: "starting"}, netip.Addr{}, nil)
		}
		return
	}
	p := n.want(&c)
	if n.begun != since { // a new process, which waits to be told
		key := c.Tailnet.AuthKey
		if r.BackendState == "Running" || r.BackendState == "Starting" {
			key = ""
		}
		if err := n.call("POST", "start", map[string]any{"UpdatePrefs": p, "AuthKey": key}, nil); err != nil {
			n.say("tailscale: " + err.Error())
			n.set(Status{State: "trouble", Note: "Tailscale couldn't start."}, netip.Addr{}, nil)
			return
		}
		n.begun, n.told, n.keyed, n.asked = since, p, key != "", time.Now()
		n.set(Status{State: "starting"}, netip.Addr{}, nil)
		return
	}
	if !n.told.same(p) {
		if n.told.ControlURL != p.ControlURL {
			n.begun = time.Time{} // another server means signing in again
			_ = n.call("POST", "logout", nil, nil)
			return
		}
		if err := n.call("PATCH", "prefs", p.masked(), nil); err != nil {
			n.say("tailscale: " + err.Error())
		} else {
			n.told = p
		}
	}

	s := Status{Note: n.badKey}
	if r.CurrentTailnet != nil {
		s.Tailnet = r.CurrentTailnet.Name
	}
	switch r.BackendState {
	case "Running":
		s.State, s.Note = "on", ""
		var addr netip.Addr
		for _, a := range r.TailscaleIPs {
			if a.Is4() {
				addr = a
			}
		}
		if r.Self != nil {
			s.Host = strings.ToLower(strings.TrimSuffix(r.Self.DNSName, "."))
			if e := r.Self.KeyExpiry; e != nil && e.Year() > 2000 {
				s.Expires = e.Unix()
			}
			for _, a := range p.AdvertiseRoutes {
				w := Way{To: a.String(), Approved: slices.Contains(r.Self.AllowedIPs, a)}
				if a.Bits() == 0 {
					if a.Addr().Is6() {
						continue
					}
					w.To = "internet"
				}
				s.Ways = append(s.Ways, w)
			}
		}
		if addr.IsValid() {
			s.Address = addr.String()
		}
		n.badKey, n.keyed = "", false
		if c.Tailnet.AuthKey != "" { // it has done its job
			_ = n.Store.Update(func(c *config.Config) error { c.Tailnet.AuthKey = ""; return nil })
		}
		if was := n.Address(); was != addr {
			log.Printf("tailscale: connected as %s (%s)", s.Host, s.Address)
		}
		n.set(s, addr, others(r.Peer))
		return
	case "NeedsMachineAuth":
		s.State = "approval"
	case "NeedsLogin":
		s.State, s.URL = "signin", r.AuthURL
		if r.AuthURL != "" {
			break
		}
		s.State = "starting"
		waited := time.Since(n.asked)
		if n.keyed && waited > 20*time.Second {
			n.badKey = "Tailscale didn't accept the auth key. It may have been used already or have expired."
			log.Print("tailscale: the auth key wasn't accepted")
			_ = n.Store.Update(func(c *config.Config) error { c.Tailnet.AuthKey = ""; return nil })
			n.keyed = false
			n.ask()
		} else if !n.keyed && (n.asked.IsZero() || waited > 25*time.Second || waited < 5*time.Second) {
			n.ask()
		}
		if waited > time.Minute {
			s.Note = "Keyhole can't reach the login server. It keeps trying."
		}
	default: // NoState, Starting, Stopped
		s.State = "starting"
	}
	n.set(s, netip.Addr{}, nil)
}

// ask starts signing in with a link.
func (n *Net) ask() {
	n.asked = time.Now().Add(-6 * time.Second)
	if err := n.call("POST", "login-interactive", nil, nil); err != nil {
		n.say("tailscale: " + err.Error())
	}
}

func others(m map[string]*peerReport) []Peer {
	out := []Peer{}
	for _, p := range m {
		host := strings.ToLower(strings.TrimSuffix(p.DNSName, "."))
		if host == "" {
			continue
		}
		q := Peer{Host: host, OS: p.OS, Online: p.Online}
		q.Name, _, _ = strings.Cut(host, ".")
		for _, a := range p.TailscaleIPs {
			if a.Is4() {
				q.Address = a.String()
			}
		}
		if q.Address != "" {
			out = append(out, q)
		}
	}
	slices.SortFunc(out, func(a, b Peer) int { return strings.Compare(a.Host, b.Host) })
	return out[:min(len(out), 500)]
}

// Leave signs this device out and forgets who it was.
func (n *Net) Leave() error {
	n.init()
	n.op.Lock()
	defer n.op.Unlock()
	if _, running, _, _ := n.h.State(); running {
		if err := n.call("POST", "logout", nil, nil); err != nil {
			log.Printf("tailscale: %v", err)
		}
	}
	n.h.Stop()
	n.begun, n.keyed, n.badKey = time.Time{}, false, ""
	n.set(Status{State: "off"}, netip.Addr{}, nil)
	return Forget(n.Dir)
}

// Forget deletes the saved identity, so whoever has the device next can't use
// the last owner's network.
func Forget(dir string) error {
	if err := os.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Tailscale explains itself at length. Only what helps goes in the log.
func (n *Net) line(s string) {
	for _, w := range []string{"panic", "fatal", "rror: ", "ailed to", "health(warnable="} {
		if strings.Contains(s, w) {
			if strings.Contains(s, "ok") && strings.HasPrefix(w, "health") {
				return
			}
			n.say("tailscale: " + s)
			return
		}
	}
}

// say logs something once in a row.
func (n *Net) say(s string) {
	n.mu.Lock()
	same := n.noise == s
	n.noise = s
	n.mu.Unlock()
	if !same {
		log.Print(s)
	}
}
