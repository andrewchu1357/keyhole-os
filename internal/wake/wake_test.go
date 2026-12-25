package wake

import (
	"bytes"
	"net"
	"testing"
)

func TestPacket(t *testing.T) {
	mac, _ := net.ParseMAC("3c:52:82:aa:bb:cc")
	p := Packet(mac)
	if len(p) != 102 || !bytes.Equal(p[:6], []byte{255, 255, 255, 255, 255, 255}) || !bytes.Equal(p[6:12], mac) || !bytes.Equal(p[96:], mac) {
		t.Errorf("% x", p)
	}
}
