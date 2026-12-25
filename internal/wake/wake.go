// Package wake turns on computers that are asleep. Their network cards stay
// awake, listening for one special message.
package wake

import (
	"bytes"
	"net"

	"keyhole/internal/config"
)

// Packet is that message: the card's own address, sixteen times over.
func Packet(mac net.HardwareAddr) []byte {
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
}

// Send wakes the computer whose network card has this address, on whichever
// network it is.
func Send(mac net.HardwareAddr) error {
	p := Packet(mac)
	ifs, err := net.Interfaces()
	if err != nil {
		return err
	}
	sent := 0
	for _, i := range ifs {
		const want = net.FlagUp | net.FlagBroadcast
		if i.Flags&want != want || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			// Being sent from an interface's own address keeps it there.
			c, err := net.DialUDP("udp4", &net.UDPAddr{IP: n.IP}, &net.UDPAddr{IP: net.IPv4bcast, Port: 9})
			if err != nil {
				continue
			}
			for range 3 { // nothing confirms that it arrived
				if _, err := c.Write(p); err == nil {
					sent++
				}
			}
			c.Close()
			break
		}
	}
	if sent == 0 {
		return config.ErrInvalid("Keyhole isn't on a network it could send that to.")
	}
	return nil
}
