package netmgr

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"time"
)

// Public time servers that welcome other people's products. The NTP pool asks
// makers of operating systems not to build in its general names.
var timeServers = []string{"time.cloudflare.com", "time.google.com"}

// askTime gets the current time from an internet time server. It doubles as
// the check for whether the internet is really reachable. It uses the name
// servers it is given, as /etc/resolv.conf can lag behind a new connection.
func askTime(server string, dns []string) (time.Time, error) {
	next := 0
	d := net.Dialer{Timeout: 5 * time.Second, Resolver: &net.Resolver{PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			to := net.JoinHostPort(dns[next%len(dns)], "53")
			next++
			return new(net.Dialer).DialContext(ctx, network, to)
		}}}
	c, err := d.Dial("udp4", net.JoinHostPort(server, "123"))
	if err != nil {
		return time.Time{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	req := make([]byte, 48)
	req[0] = 0x23 // version 4, client
	sent := time.Now()
	binary.BigEndian.PutUint64(req[40:], uint64(sent.UnixNano())) // echoed back; only used to match the reply
	if _, err := c.Write(req); err != nil {
		return time.Time{}, err
	}
	r := make([]byte, 64)
	n, err := c.Read(r)
	if err != nil {
		return time.Time{}, err
	}
	rtt := time.Since(sent)
	return parseTime(req, r[:n], rtt)
}

func parseTime(req, r []byte, rtt time.Duration) (time.Time, error) {
	if len(r) < 48 || r[0]&7 != 4 || r[1] == 0 || r[1] > 15 || r[0]>>6 == 3 ||
		binary.BigEndian.Uint64(r[24:]) != binary.BigEndian.Uint64(req[40:]) {
		return time.Time{}, errors.New("unusable reply from time server")
	}
	const toUnix = 2208988800
	sec := int64(binary.BigEndian.Uint32(r[40:])) - toUnix
	if sec < 0 { // the 32-bit counter wraps in 2036
		sec += 1 << 32
	}
	frac := int64(binary.BigEndian.Uint32(r[44:])) * 1e9 >> 32
	return time.Unix(sec, frac).Add(rtt / 2), nil
}
