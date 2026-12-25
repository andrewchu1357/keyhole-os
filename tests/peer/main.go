// Peer plays the rest of the world in the emulator tests: a home router with
// the internet behind it, or a phone looking for a .local name.
package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"keyhole/internal/netsrv"
)

func main() {
	log.SetFlags(0)
	switch {
	case len(os.Args) == 4 && os.Args[1] == "router":
		router(os.Args[2], netip.MustParseAddr(os.Args[3]))
	case len(os.Args) == 4 && os.Args[1] == "mdns":
		mdns(os.Args[2], os.Args[3])
	case len(os.Args) == 5 && os.Args[1] == "put":
		put(os.Args[2], os.Args[3], os.Args[4])
	case len(os.Args) == 4 && os.Args[1] == "del":
		del(os.Args[2], os.Args[3])
	case len(os.Args) == 5 && os.Args[1] == "term":
		term(os.Args[2], os.Args[3], os.Args[4])
	case len(os.Args) == 4 && os.Args[1] == "relay":
		relay(os.Args[2], os.Args[3])
	case len(os.Args) > 4 && os.Args[1] == "poll":
		poll(os.Args[2], os.Args[3], os.Args[4:])
	case len(os.Args) == 2 && os.Args[1] == "cable":
		cable()
	default:
		log.Fatal("peer router <iface> <address> | cable | relay <address> <address> | mdns <iface> <name.local> | put <url> <cookie> <file> | del <url> <cookie> | poll <host> <cookie> <seconds>:<path>... | term <host> <cookie> <typed>")
	}
}

// poll asks for the same things over and over, like a page that is open.
func poll(host, cookie string, what []string) {
	for i, w := range what {
		secs, path, _ := strings.Cut(w, ":")
		every, err := strconv.ParseFloat(secs, 64)
		if err != nil {
			log.Fatal(err)
		}
		ask := func() {
			q, _ := http.NewRequest("GET", "http://"+host+path, nil)
			q.Header.Set("Cookie", cookie)
			r, err := http.DefaultClient.Do(q)
			if err != nil {
				log.Print(err)
				return
			}
			n, _ := io.Copy(io.Discard, r.Body)
			r.Body.Close()
			if i == 0 {
				fmt.Println(r.StatusCode, n)
			}
		}
		go func() {
			for {
				ask()
				time.Sleep(time.Duration(every * float64(time.Second)))
			}
		}()
	}
	select {}
}

// relay passes connections on, so that something elsewhere seems to be here.
func relay(from, to string) {
	l, err := net.Listen("tcp", from)
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer c.Close()
			up, err := net.Dial("tcp", to)
			if err != nil {
				return
			}
			defer up.Close()
			go func() { io.Copy(up, c); up.Close() }()
			io.Copy(c, up)
		}()
	}
}

// del is for what BusyBox's wget can't ask.
func del(url, cookie string) {
	req, err := http.NewRequest("DELETE", url, nil)
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Cookie", cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Status)
}

// router hands out addresses, and answers every name, web page and time
// question itself, as if it were the internet.
func router(iface string, self netip.Addr) {
	if _, err := netsrv.NewDHCP(self, func() bool { return true }).Serve(iface); err != nil {
		log.Fatal(err)
	}
	dns := &netsrv.DNS{Self: self, IsUs: func(string) bool { return true }, Upstream: func() []string { return nil }}
	if _, err := dns.Serve(iface); err != nil {
		log.Fatal(err)
	}
	go func() {
		c, err := net.ListenPacket("udp4", ":123")
		if err != nil {
			log.Fatal(err)
		}
		b := make([]byte, 100)
		start, base := time.Now(), time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil || n < 48 {
				continue
			}
			r := make([]byte, 48)
			r[0], r[1] = 0x24, 1
			copy(r[24:32], b[40:48])
			t := base.Add(time.Since(start))
			binary.BigEndian.PutUint32(r[40:], uint32(t.Unix()+2208988800))
			c.WriteTo(r, from)
		}
	}()
	log.Print("router ready")
	log.Fatal(http.ListenAndServe(":80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "hello from the internet, %s\n", r.Host)
	})))
}

// cable plugs the pretend USB device port into the pretend computer, by
// handing each kernel driver one end of a connection.
func cable() {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	a, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		log.Fatal(err)
	}
	b, err := l.Accept()
	if err != nil {
		log.Fatal(err)
	}
	fa, err := a.(*net.TCPConn).File()
	if err != nil {
		log.Fatal(err)
	}
	fb, err := b.(*net.TCPConn).File()
	if err != nil {
		log.Fatal(err)
	}
	const highSpeed, id = 3, 1<<16 | 2
	if err := os.WriteFile("/sys/devices/platform/usbip-vudc.0/usbip_sockfd", fmt.Append(nil, fa.Fd()), 0); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("/sys/devices/platform/vhci_hcd.0/attach", fmt.Appendf(nil, "0 %d %d %d", fb.Fd(), id, highSpeed), 0); err != nil {
		log.Fatal(err)
	}
}

// put uploads a file.
func put(url, cookie, file string) {
	f, err := os.Open(file)
	if err != nil {
		log.Fatal(err)
	}
	q, err := http.NewRequest("PUT", url, f)
	if err != nil {
		log.Fatal(err)
	}
	if fi, err := f.Stat(); err == nil {
		q.ContentLength = fi.Size()
	}
	q.Header.Set("Cookie", cookie)
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		log.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	fmt.Println(r.StatusCode, string(b))
}

// term opens the terminal page's connection, types something, and prints what
// comes back until the shell ends.
func term(host, cookie, typed string) {
	c, err := net.Dial("tcp", host)
	if err != nil {
		log.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(c, "GET /api/terminal HTTP/1.1\r\nHost: %[1]s\r\nOrigin: http://%[1]s\r\nCookie: %[2]s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", host, cookie)
	send := func(op byte, p string) { // a zero mask leaves the bytes as they are
		b := []byte{0x80 | op, 0x80 | 126, byte(len(p) >> 8), byte(len(p)), 0, 0, 0, 0}
		c.Write(append(b, p...))
	}
	send(1, `{"rows":31,"cols":97}`)
	send(2, typed+"\nexit\n")
	b, _ := io.ReadAll(c)
	os.Stdout.Write(b)
}

// mdns asks the local network for a name, like a phone does for name.local.
func mdns(iface, name string) {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		log.Fatal(err)
	}
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	c, err := net.ListenMulticastUDP("udp4", ifi, group)
	if err != nil {
		log.Fatal(err)
	}
	q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, _ := q.Pack()
	if _, err := c.WriteToUDP(b, group); err != nil {
		log.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(8 * time.Second))
	buf := make([]byte, 1500)
	for {
		n, _, err := c.ReadFromUDP(buf)
		if err != nil {
			log.Fatal("no answer")
		}
		var m dnsmessage.Message
		if m.Unpack(buf[:n]) != nil {
			continue
		}
		for _, a := range m.Answers {
			if r, ok := a.Body.(*dnsmessage.AResource); ok && a.Header.Name.String() == name+"." {
				fmt.Println(netip.AddrFrom4(r.A))
				return
			}
		}
	}
}
