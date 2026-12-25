// Package netsrv has the small network services Keyhole runs on its own
// networks: handing out addresses, answering names, and being findable as
// name.local.
package netsrv

import (
	"encoding/binary"
	"hash/fnv"
	"log"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	dhcpDiscover = 1
	dhcpOffer    = 2
	dhcpRequest  = 3
	dhcpDecline  = 4
	dhcpAck      = 5
	dhcpNak      = 6
	dhcpRelease  = 7
	dhcpInform   = 8

	leaseTime = 2 * time.Hour
	firstHost = 20
	lastHost  = 220
)

// Lease is one address handed out.
type Lease struct {
	MAC     string    `json:"mac"`
	IP      string    `json:"ip"`
	Name    string    `json:"name"`
	Since   time.Time `json:"-"`
	Expires time.Time `json:"-"`
	bound   bool
	bad     bool // someone else already uses this address
}

// DHCP serves a /24 on one interface.
type DHCP struct {
	self    netip.Addr
	gateway func() bool // whether to offer ourselves as router and DNS
	mu      sync.Mutex
	byMAC   map[string]*Lease
	byHost  map[byte]*Lease
	now     func() time.Time
}

// NewDHCP makes a server whose own address is self.
func NewDHCP(self netip.Addr, gateway func() bool) *DHCP {
	return &DHCP{self: self, gateway: gateway, byMAC: map[string]*Lease{}, byHost: map[byte]*Lease{}, now: time.Now}
}

// Serve answers requests on iface until the returned stop function is called.
func (d *DHCP) Serve(iface string) (stop func(), err error) {
	c, err := listenOn(iface, ":67", false)
	if err != nil {
		return nil, err
	}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				if isClosed(err) {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			if reply, unicast := d.handle(buf[:n]); reply != nil {
				dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), 68)
				if unicast && from.Addr().Unmap().Is4() && !from.Addr().Unmap().IsUnspecified() {
					dst = netip.AddrPortFrom(from.Addr().Unmap(), 68)
				}
				if _, err := c.WriteToUDPAddrPort(reply, dst); err != nil {
					log.Printf("dhcp %s: %v", iface, err)
				}
			}
		}
	}()
	return func() { c.Close() }, nil
}

func (d *DHCP) addr(host byte) netip.Addr {
	a := d.self.As4()
	a[3] = host
	return netip.AddrFrom4(a)
}

// handle processes one packet and returns the reply, if any.
func (d *DHCP) handle(p []byte) (reply []byte, unicast bool) {
	if len(p) < 240 || p[0] != 1 || p[1] != 1 || p[2] != 6 || binary.BigEndian.Uint32(p[236:]) != 0x63825363 {
		return nil, false
	}
	opts := parseOptions(p[240:])
	if len(opts[53]) != 1 {
		return nil, false
	}
	mac := net.HardwareAddr(p[28:34]).String()
	ciaddr := netip.AddrFrom4([4]byte(p[12:16]))
	want := ciaddr
	if o := opts[50]; len(o) == 4 {
		want = netip.AddrFrom4([4]byte(o))
	}
	forUs := true
	if o := opts[54]; len(o) == 4 && netip.AddrFrom4([4]byte(o)) != d.self {
		forUs = false
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	switch opts[53][0] {
	case dhcpDiscover:
		l := d.pick(mac, want)
		if l == nil {
			log.Printf("dhcp: no free addresses for %s", mac)
			return nil, false
		}
		if n := hostName(opts[12]); n != "" {
			l.Name = n
		}
		if !l.bound {
			l.Expires = d.now().Add(time.Minute)
		}
		return d.build(p, dhcpOffer, netip.MustParseAddr(l.IP)), false

	case dhcpRequest:
		if !forUs { // it chose another server's offer
			if l := d.byMAC[mac]; l != nil && !l.bound {
				d.forget(l)
			}
			return nil, false
		}
		l := d.pick(mac, want)
		if l == nil || l.IP != want.String() {
			return d.build(p, dhcpNak, netip.Addr{}), false
		}
		if n := hostName(opts[12]); n != "" {
			l.Name = n
		}
		if !l.bound {
			l.bound, l.Since = true, d.now()
		}
		l.Expires = d.now().Add(leaseTime)
		return d.build(p, dhcpAck, want), !ciaddr.IsUnspecified()

	case dhcpRelease:
		if l := d.byMAC[mac]; l != nil && l.IP == ciaddr.String() {
			d.forget(l)
		}
	case dhcpDecline:
		if l := d.byMAC[mac]; l != nil {
			delete(d.byMAC, mac)
			l.bad, l.bound, l.Expires = true, false, d.now().Add(10*time.Minute)
		}
	case dhcpInform:
		return d.build(p, dhcpAck, netip.Addr{}), true
	}
	return nil, false
}

func (d *DHCP) forget(l *Lease) {
	delete(d.byMAC, l.MAC)
	delete(d.byHost, netip.MustParseAddr(l.IP).As4()[3])
}

// pick finds the address for a device: the one it already has, then the one it
// asks for, then a stable choice based on its MAC so it usually gets the same
// address even after Keyhole restarts.
func (d *DHCP) pick(mac string, want netip.Addr) *Lease {
	if l := d.byMAC[mac]; l != nil {
		return l
	}
	take := func(h byte) *Lease {
		if h < firstHost || h > lastHost {
			return nil
		}
		if old := d.byHost[h]; old != nil {
			if d.now().Before(old.Expires) {
				return nil
			}
			d.forget(old)
		}
		l := &Lease{MAC: mac, IP: d.addr(h).String()}
		d.byMAC[mac], d.byHost[h] = l, l
		return l
	}
	if want.Is4() && d.addr(want.As4()[3]) == want {
		if l := take(want.As4()[3]); l != nil {
			return l
		}
	}
	h := fnv.New32a()
	h.Write([]byte(mac))
	const span = lastHost - firstHost + 1
	start := h.Sum32() % span
	for i := uint32(0); i < span; i++ {
		if l := take(byte(firstHost + (start+i)%span)); l != nil {
			return l
		}
	}
	return nil
}

// Leases lists devices that currently hold an address.
func (d *DHCP) Leases() []Lease {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Lease
	for _, l := range d.byMAC {
		if l.bound && d.now().Before(l.Expires) {
			out = append(out, *l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}

func (d *DHCP) build(req []byte, kind byte, ip netip.Addr) []byte {
	r := make([]byte, 240, 320)
	r[0], r[1], r[2] = 2, 1, 6
	copy(r[4:8], req[4:8])     // transaction id
	copy(r[10:12], req[10:12]) // flags
	if kind != dhcpNak {
		copy(r[12:16], req[12:16]) // ciaddr
	}
	if ip.Is4() {
		a := ip.As4()
		copy(r[16:20], a[:])
	}
	self := d.self.As4()
	copy(r[24:28], req[24:28]) // giaddr
	copy(r[28:44], req[28:44]) // hardware address
	binary.BigEndian.PutUint32(r[236:], 0x63825363)
	opt := func(code byte, v ...byte) { r = append(append(r, code, byte(len(v))), v...) }
	opt(53, kind)
	opt(54, self[:]...)
	if kind != dhcpNak {
		if ip.Is4() {
			var t [4]byte
			binary.BigEndian.PutUint32(t[:], uint32(leaseTime/time.Second))
			opt(51, t[:]...)
		}
		opt(1, 255, 255, 255, 0)
		opt(28, self[0], self[1], self[2], 255)
		if d.gateway() {
			opt(3, self[:]...)
			opt(6, self[:]...)
		}
	}
	r = append(r, 255)
	for len(r) < 300 { // some old clients drop shorter replies
		r = append(r, 0)
	}
	return r
}

func parseOptions(b []byte) map[byte][]byte {
	o := map[byte][]byte{}
	for i := 0; i < len(b); {
		c := b[i]
		i++
		if c == 0 {
			continue
		}
		if c == 255 || i >= len(b) {
			break
		}
		n := int(b[i])
		i++
		if i+n > len(b) {
			break
		}
		if _, dup := o[c]; !dup {
			o[c] = b[i : i+n]
		}
		i += n
	}
	return o
}

// hostName cleans up the name a device gives for itself. It ends up on screen.
func hostName(b []byte) string {
	s := strings.TrimRight(string(b), "\x00")
	if !utf8.ValidString(s) || len(s) > 63 {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
