package netsrv

import (
	"net/netip"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var mdnsGroup = netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 251}), 5353)

// MDNS makes Keyhole reachable as name.local on one interface.
type MDNS struct {
	Self  netip.Addr
	Names func() []string // without ".local"
}

// Serve joins the mDNS group on iface until stop is called.
func (m *MDNS) Serve(iface string) (stop func(), err error) {
	c, err := listenOn(iface, "0.0.0.0:5353", true)
	if err != nil {
		return nil, err
	}
	rc, err := c.SyscallConn()
	if err == nil {
		self := m.Self.As4()
		var serr error
		err = rc.Control(func(fd uintptr) {
			f := int(fd)
			if serr = syscall.SetsockoptIPMreq(f, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP,
				&syscall.IPMreq{Multiaddr: mdnsGroup.Addr().As4(), Interface: self}); serr != nil {
				return
			}
			_ = syscall.SetsockoptInet4Addr(f, syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, self)
			_ = syscall.SetsockoptInt(f, syscall.IPPROTO_IP, syscall.IP_MULTICAST_TTL, 255)
			_ = syscall.SetsockoptInt(f, syscall.IPPROTO_IP, syscall.IP_MULTICAST_LOOP, 0)
		})
		if err == nil {
			err = serr
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	go func() { // say hello so caches learn the address straight away
		for i := 0; i < 3; i++ {
			for _, n := range m.Names() {
				if r := m.announce(n); r != nil {
					c.WriteToUDPAddrPort(r, mdnsGroup)
				}
			}
			time.Sleep(time.Second)
		}
	}()
	go func() {
		buf := make([]byte, 9000)
		for {
			n, from, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				if isClosed(err) {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			r, unicast := m.answer(buf[:n], from.Port() != 5353)
			if r == nil {
				continue
			}
			to := mdnsGroup
			if unicast {
				to = from
			}
			c.WriteToUDPAddrPort(r, to)
		}
	}()
	return func() { c.Close() }, nil
}

const (
	cacheFlush = 1 << 15
	mdnsTTL    = 120
	typeNSEC   = 47
)

// answer replies to a query. legacy is set for ordinary resolvers that sent an
// mDNS question from a normal port; they expect a normal DNS reply.
func (m *MDNS) answer(q []byte, legacy bool) (out []byte, unicast bool) {
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil || h.Response || h.OpCode != 0 {
		return nil, false
	}
	names := m.Names()
	var match []dnsmessage.Question
	unicast = true
	for {
		qn, err := p.Question()
		if err != nil {
			break
		}
		class := qn.Class &^ cacheFlush
		if class != dnsmessage.ClassINET && class != dnsmessage.ClassANY {
			continue
		}
		if qn.Type != dnsmessage.TypeA && qn.Type != dnsmessage.TypeAAAA && qn.Type != dnsmessage.TypeALL {
			continue
		}
		name := strings.TrimSuffix(strings.ToLower(qn.Name.String()), ".local.")
		for _, n := range names {
			if n == name {
				match = append(match, qn)
				unicast = unicast && qn.Class&cacheFlush != 0
			}
		}
	}
	if len(match) == 0 {
		return nil, false
	}
	head := dnsmessage.Header{Response: true, Authoritative: true}
	class, ttl := dnsmessage.ClassINET|cacheFlush, uint32(mdnsTTL)
	if legacy {
		head.ID, class, ttl, unicast = h.ID, dnsmessage.ClassINET, 10, true
	}
	b := dnsmessage.NewBuilder(nil, head)
	if legacy {
		if b.StartQuestions() != nil || b.Question(match[0]) != nil {
			return nil, false
		}
		match = match[:1]
	}
	if b.StartAnswers() != nil {
		return nil, false
	}
	for _, qn := range match {
		if m.records(&b, qn.Name, class, ttl) != nil {
			return nil, false
		}
	}
	out, err = b.Finish()
	if err != nil {
		return nil, false
	}
	return out, unicast
}

// records writes our address plus a note that there is no IPv6 one. Without
// that note some systems wait several seconds for an AAAA answer.
func (m *MDNS) records(b *dnsmessage.Builder, name dnsmessage.Name, class dnsmessage.Class, ttl uint32) error {
	h := dnsmessage.ResourceHeader{Name: name, Class: class, TTL: ttl}
	if err := b.AResource(h, dnsmessage.AResource{A: m.Self.As4()}); err != nil {
		return err
	}
	var data []byte
	for _, l := range strings.Split(strings.TrimSuffix(name.String(), "."), ".") {
		data = append(append(data, byte(len(l))), l...)
	}
	data = append(data, 0, 0, 1, 0x40) // end of name, window 0, one byte, bit for type A
	return b.UnknownResource(h, dnsmessage.UnknownResource{Type: typeNSEC, Data: data})
}

func (m *MDNS) announce(name string) []byte {
	n, err := dnsmessage.NewName(name + ".local.")
	if err != nil {
		return nil
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Authoritative: true})
	if b.StartAnswers() != nil || m.records(&b, n, dnsmessage.ClassINET|cacheFlush, mdnsTTL) != nil {
		return nil
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}
