package netsrv

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var self = netip.MustParseAddr("10.55.0.1")

func dhcpMsg(kind byte, mac byte, ciaddr string, opts map[byte][]byte) []byte {
	p := make([]byte, 240)
	p[0], p[1], p[2] = 1, 1, 6
	copy(p[4:], []byte{1, 2, 3, 4})
	copy(p[28:], []byte{2, 0, 0, 0, 0, mac})
	if ciaddr != "" {
		a := netip.MustParseAddr(ciaddr).As4()
		copy(p[12:], a[:])
	}
	binary.BigEndian.PutUint32(p[236:], 0x63825363)
	p = append(p, 53, 1, kind)
	for k, v := range opts {
		p = append(append(p, k, byte(len(v))), v...)
	}
	return append(p, 255)
}

func ip4(s string) []byte { a := netip.MustParseAddr(s).As4(); return a[:] }

func read(t *testing.T, r []byte) (kind byte, ip netip.Addr, o map[byte][]byte) {
	t.Helper()
	if len(r) < 300 || r[0] != 2 || r[4] != 1 || r[7] != 4 {
		t.Fatalf("bad reply %x", r)
	}
	o = parseOptions(r[240:])
	return o[53][0], netip.AddrFrom4([4]byte(r[16:20])), o
}

func TestDHCPJoin(t *testing.T) {
	gw := true
	d := NewDHCP(self, func() bool { return gw })
	r, _ := d.handle(dhcpMsg(dhcpDiscover, 7, "", map[byte][]byte{12: []byte("Pixel\x00\x07")}))
	kind, ip, o := read(t, r)
	if kind != dhcpOffer || !same(o[3], self) || !same(o[6], self) || len(o[1]) != 4 {
		t.Fatal(kind, ip, o)
	}
	if len(d.Leases()) != 0 {
		t.Error("an offer isn't a lease yet")
	}
	a := ip.As4()
	r, _ = d.handle(dhcpMsg(dhcpRequest, 7, "", map[byte][]byte{50: a[:], 54: ip4("10.55.0.1")}))
	if k, got, _ := read(t, r); k != dhcpAck || got != ip {
		t.Fatal(k, got)
	}
	l := d.Leases()
	if len(l) != 1 || l[0].Name != "Pixel" || l[0].IP != ip.String() {
		t.Fatalf("%+v", l)
	}
	// Same phone, after Keyhole restarts and forgets everything.
	d2 := NewDHCP(self, func() bool { return true })
	r, _ = d2.handle(dhcpMsg(dhcpDiscover, 7, "", nil))
	if _, again, _ := read(t, r); again != ip {
		t.Error("address changed after a restart:", ip, again)
	}
	// A renewal goes straight back to the device.
	if _, uni := d.handle(dhcpMsg(dhcpRequest, 7, ip.String(), nil)); !uni {
		t.Error("renewals should be unicast")
	}
	gw = false
	r, _ = d.handle(dhcpMsg(dhcpRequest, 7, ip.String(), nil))
	if _, _, o := read(t, r); o[3] != nil || o[6] != nil {
		t.Error("must not claim to be a route when there isn't one")
	}
}

func same(b []byte, a netip.Addr) bool { x := a.As4(); return string(b) == string(x[:]) }

func TestDHCPEdges(t *testing.T) {
	now := time.Now()
	d := NewDHCP(self, func() bool { return true })
	d.now = func() time.Time { return now }
	// Left over from another network: refuse quickly so it asks afresh.
	r, _ := d.handle(dhcpMsg(dhcpRequest, 1, "", map[byte][]byte{50: ip4("192.168.1.9")}))
	if k, _, _ := read(t, r); k != dhcpNak {
		t.Error("wanted a NAK, got", k)
	}
	// Meant for a different server.
	if r, _ := d.handle(dhcpMsg(dhcpRequest, 1, "", map[byte][]byte{50: ip4("10.55.0.30"), 54: ip4("10.55.0.2")})); r != nil {
		t.Error("answered a request for another server")
	}
	// Nobody may take our address, or somebody else's.
	d.handle(dhcpMsg(dhcpRequest, 2, "", map[byte][]byte{50: ip4("10.55.0.50")}))
	for _, want := range []string{"10.55.0.1", "10.55.0.50", "10.55.0.255"} {
		r, _ := d.handle(dhcpMsg(dhcpRequest, 3, "", map[byte][]byte{50: ip4(want)}))
		if k, _, _ := read(t, r); k != dhcpNak {
			t.Error("gave out", want)
		}
	}
	// Fill it up; then expiry frees addresses.
	full := 0
	for m := 0; m < 256; m++ {
		p := dhcpMsg(dhcpDiscover, byte(m), "", nil)
		p[32] = 9
		if r, _ := d.handle(p); r != nil {
			full++
		}
	}
	if full > lastHost-firstHost+1 {
		t.Error("more addresses than exist:", full)
	}
	now = now.Add(3 * leaseTime)
	if r, _ := d.handle(dhcpMsg(dhcpDiscover, 200, "", nil)); r == nil {
		t.Error("expired addresses aren't reused")
	}
	for _, junk := range [][]byte{nil, make([]byte, 239), make([]byte, 300), dhcpMsg(0, 1, "", nil)[:241]} {
		if r, _ := d.handle(junk); r != nil {
			t.Error("replied to junk")
		}
	}
}

func query(t *testing.T, name string, typ dnsmessage.Type, class dnsmessage.Class) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 77, RecursionDesired: true})
	b.StartQuestions()
	if err := b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: class}); err != nil {
		t.Fatal(err)
	}
	q, _ := b.Finish()
	return q
}

func parse(t *testing.T, r []byte) dnsmessage.Message {
	t.Helper()
	var m dnsmessage.Message
	if err := m.Unpack(r); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDNS(t *testing.T) {
	var up []string
	s := &DNS{Self: self, IsUs: func(n string) bool { return n == "attic-pi.local" }, Upstream: func() []string { return up }}
	asked := 0
	fwd := func(server string, _ netip.Addr, q []byte) ([]byte, error) {
		if asked++; server == "bad" {
			return nil, errors.New("no")
		}
		r := append([]byte(nil), q...)
		r[2] |= 0x80
		return r, nil
	}
	a := func(m dnsmessage.Message) string {
		if len(m.Answers) != 1 {
			return ""
		}
		return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A).String()
	}
	// No internet: everything leads here, which triggers the sign-in popup.
	m := parse(t, s.answer(query(t, "captive.apple.com.", dnsmessage.TypeA, dnsmessage.ClassINET), netip.Addr{}, fwd))
	if a(m) != "10.55.0.1" || m.ID != 77 || asked != 0 {
		t.Error("captive answer", m)
	}
	m = parse(t, s.answer(query(t, "captive.apple.com.", dnsmessage.TypeAAAA, dnsmessage.ClassINET), netip.Addr{}, fwd))
	if len(m.Answers) != 0 || m.RCode != 0 {
		t.Error("AAAA should be empty", m)
	}
	up = []string{"bad", "good"}
	m = parse(t, s.answer(query(t, "Attic-Pi.local.", dnsmessage.TypeA, dnsmessage.ClassINET), netip.Addr{}, fwd))
	if a(m) != "10.55.0.1" || asked != 0 {
		t.Error("own name", m)
	}
	if m = parse(t, s.answer(query(t, "example.com.", dnsmessage.TypeA, dnsmessage.ClassINET), netip.Addr{}, fwd)); asked != 2 || !m.Response {
		t.Error("should try the next server", asked)
	}
	up = []string{"bad"}
	if m = parse(t, s.answer(query(t, "example.com.", dnsmessage.TypeA, dnsmessage.ClassINET), netip.Addr{}, fwd)); m.RCode != dnsmessage.RCodeServerFailure {
		t.Error("want SERVFAIL", m.RCode)
	}
	if s.answer([]byte{1, 2, 3}, netip.Addr{}, fwd) != nil {
		t.Error("answered junk")
	}
}

func TestMDNS(t *testing.T) {
	m := &MDNS{Self: self, Names: func() []string { return []string{"attic-pi", "keyhole"} }}
	r, uni := m.answer(query(t, "KEYHOLE.local.", dnsmessage.TypeA, dnsmessage.ClassINET), false)
	msg := parse(t, r)
	if uni || len(msg.Answers) != 2 || msg.ID != 0 || msg.Answers[0].Header.Class != dnsmessage.ClassINET|cacheFlush {
		t.Errorf("%v %+v", uni, msg)
	}
	if msg.Answers[1].Header.Type != typeNSEC {
		t.Error("no note about the missing IPv6 address")
	}
	r, uni = m.answer(query(t, "attic-pi.local.", dnsmessage.TypeAAAA, dnsmessage.ClassINET), true)
	if msg = parse(t, r); !uni || msg.ID != 77 || len(msg.Questions) != 1 {
		t.Errorf("legacy reply: %v %+v", uni, msg)
	}
	if _, uni = m.answer(query(t, "keyhole.local.", dnsmessage.TypeA, dnsmessage.ClassINET|cacheFlush), false); !uni {
		t.Error("unicast was asked for")
	}
	if r, _ := m.answer(query(t, "printer.local.", dnsmessage.TypeA, dnsmessage.ClassINET), false); r != nil {
		t.Error("answered for somebody else")
	}
	if len(parse(t, m.announce("attic-pi")).Answers) != 2 {
		t.Error("announce")
	}
}

func FuzzHandlers(f *testing.F) {
	f.Add(dhcpMsg(dhcpDiscover, 1, "", nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		NewDHCP(self, func() bool { return true }).handle(b)
		(&MDNS{Self: self, Names: func() []string { return []string{"keyhole"} }}).answer(b, false)
		(&DNS{Self: self, IsUs: func(string) bool { return false }, Upstream: func() []string { return nil }}).answer(b, netip.Addr{}, nil)
	})
}
