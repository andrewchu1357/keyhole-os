package netsrv

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func isClosed(err error) bool { return errors.Is(err, net.ErrClosed) }

// DNS answers name lookups on Keyhole's own networks. When there is no
// internet to pass on, every name leads back to Keyhole, which is what makes
// phones pop up the "sign in to network" page by themselves.
type DNS struct {
	Self     netip.Addr
	IsUs     func(name string) bool // name is lower case without the final dot
	Upstream func() []string        // empty means there is no internet to share
	Blocker  *Blocker               // nil lets every name through
	// Lookup knows names that no server elsewhere does, such as those of
	// computers on the owner's tailnet. Nil, or a zero address, for none.
	Lookup func(name string) netip.Addr
	// Filter is the address of another program that should answer first, such
	// as an ad blocker, or "" when there is none. If it doesn't answer, lookups
	// carry on without it.
	Filter func() string
}

const dnsTTL = 5

// Serve listens on Self's port 53 until stop is called.
func (s *DNS) Serve(iface string) (stop func(), err error) {
	at := netip.AddrPortFrom(s.Self, 53).String()
	u, err := listenOn(iface, at, false)
	if err != nil {
		return nil, err
	}
	t, err := net.Listen("tcp4", at)
	if err != nil {
		u.Close()
		return nil, err
	}
	slots := make(chan struct{}, 64) // bounds memory if a device floods us
	go func() {
		for {
			buf := make([]byte, 1500)
			n, from, err := u.ReadFromUDPAddrPort(buf)
			if err != nil {
				if isClosed(err) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					if r := s.answer(buf[:n], from.Addr(), forwardUDP); r != nil {
						u.WriteToUDPAddrPort(r, from)
					}
				}()
			default:
			}
		}
	}()
	go func() {
		for {
			c, err := t.Accept()
			if err != nil {
				if isClosed(err) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					defer c.Close()
					c.SetDeadline(time.Now().Add(8 * time.Second))
					q, err := readTCP(c)
					if err != nil {
						return
					}
					var from netip.Addr
					if a, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
						from = a.Addr()
					}
					if r := s.answer(q, from, forwardTCP); r != nil {
						writeTCP(c, r)
					}
				}()
			default:
				c.Close()
			}
		}
	}()
	return func() { u.Close(); t.Close() }, nil
}

// forwarder passes a question on to a server. as is the address to ask from,
// if it matters.
type forwarder func(server string, as netip.Addr, q []byte) ([]byte, error)

func (s *DNS) answer(q []byte, from netip.Addr, forward forwarder) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(q)
	if err != nil || h.Response {
		return nil
	}
	qn, err := p.Question()
	if err != nil {
		return reply(h, nil, netip.Addr{}, dnsmessage.RCodeFormatError)
	}
	name := strings.TrimSuffix(strings.ToLower(qn.Name.String()), ".")
	if s.IsUs(name) {
		return reply(h, &qn, s.Self, dnsmessage.RCodeSuccess)
	}
	if s.Lookup != nil {
		if a := s.Lookup(name); a.IsValid() {
			return reply(h, &qn, a, dnsmessage.RCodeSuccess)
		}
	}
	up := s.Upstream()
	if len(up) == 0 {
		return reply(h, &qn, s.Self, dnsmessage.RCodeSuccess)
	}
	if s.Blocker.Blocked(name) {
		return reply(h, &qn, netip.IPv4Unspecified(), dnsmessage.RCodeSuccess)
	}
	// Firefox asks for this name to find out whether the network does its own
	// filtering, and if so leaves lookups to it.
	if name == "use-application-dns.net" && s.Blocker.On() {
		return reply(h, &qn, netip.Addr{}, dnsmessage.RCodeNameError)
	}
	if strings.HasSuffix(name, ".local") || !strings.Contains(name, ".") {
		return reply(h, &qn, netip.Addr{}, dnsmessage.RCodeNameError)
	}
	if s.Filter != nil {
		if f := s.Filter(); f != "" {
			if r, err := forward(f, standIn(from), q); err == nil && len(r) >= 12 && r[0] == q[0] && r[1] == q[1] {
				return r
			}
		}
	}
	for _, server := range up {
		if r, err := forward(server, netip.Addr{}, q); err == nil && len(r) >= 12 && r[0] == q[0] && r[1] == q[1] {
			return r
		}
	}
	return reply(h, &qn, netip.Addr{}, dnsmessage.RCodeServerFailure)
}

// standIn gives each device a local address of its own, so that a filter on
// this board can tell them apart: 10.55.0.23 becomes 127.55.0.23.
func standIn(a netip.Addr) netip.Addr {
	if a = a.Unmap(); !a.Is4() {
		return netip.Addr{}
	}
	b := a.As4()
	b[0] = 127
	return netip.AddrFrom4(b)
}

func place(server string) string {
	if strings.Contains(server, ":") {
		return server
	}
	return net.JoinHostPort(server, "53")
}

// reply builds a response. A valid addr is given as the answer to A questions;
// other question types get an empty success so clients settle for IPv4.
func reply(h dnsmessage.Header, q *dnsmessage.Question, addr netip.Addr, code dnsmessage.RCode) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID: h.ID, Response: true, OpCode: h.OpCode, Authoritative: true,
		RecursionDesired: h.RecursionDesired, RecursionAvailable: true, RCode: code,
	})
	b.EnableCompression()
	if q != nil {
		if b.StartQuestions() != nil || b.Question(*q) != nil {
			return nil
		}
		if addr.Is4() && (q.Type == dnsmessage.TypeA || q.Type == dnsmessage.TypeALL) {
			if b.StartAnswers() != nil || b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: dnsTTL},
				dnsmessage.AResource{A: addr.As4()}) != nil {
				return nil
			}
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

func forwardUDP(server string, as netip.Addr, q []byte) ([]byte, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	if as.IsValid() {
		d.LocalAddr = net.UDPAddrFromAddrPort(netip.AddrPortFrom(as, 0))
	}
	c, err := d.Dial("udp4", place(server))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2500 * time.Millisecond))
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 2 && buf[0] == q[0] && buf[1] == q[1] {
			return buf[:n], nil
		}
	}
}

func forwardTCP(server string, as netip.Addr, q []byte) ([]byte, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	if as.IsValid() {
		d.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(as, 0))
	}
	c, err := d.Dial("tcp4", place(server))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if err := writeTCP(c, q); err != nil {
		return nil, err
	}
	return readTCP(c)
}

func readTCP(c io.Reader) ([]byte, error) {
	var n [2]byte
	if _, err := io.ReadFull(c, n[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(n[:]))
	_, err := io.ReadFull(c, b)
	return b, err
}

func writeTCP(c io.Writer, m []byte) error {
	if len(m) > 65535 {
		return errors.New("message too long")
	}
	_, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(m))), m...))
	return err
}
