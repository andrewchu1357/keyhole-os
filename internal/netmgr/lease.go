package netmgr

import (
	"net/netip"
	"path/filepath"
	"strings"
)

// lease is what a router gave us. The udhcpc script writes it.
type lease struct {
	IP     string
	Router string
	DNS    []string
}

func leasePath(iface string) string { return filepath.Join(runDir, "lease."+iface) }

// clashPath is where udhcpc.sh notes an address it turned down, because
// Keyhole's own networks use the same ones.
func clashPath(iface string) string { return filepath.Join(runDir, "clash."+iface) }

func readLease(iface string) *lease { return parseLease(readTrim(leasePath(iface))) }

func parseLease(s string) *lease {
	f := fields(s)
	if _, err := netip.ParseAddr(f["ip"]); err != nil {
		return nil
	}
	l := &lease{IP: f["ip"], Router: f["router"]}
	for _, d := range strings.Fields(f["dns"]) {
		if a, err := netip.ParseAddr(d); err == nil && a.Is4() {
			l.DNS = append(l.DNS, d)
		}
	}
	return l
}

func (m *Manager) startDHCPClient(iface, hostname string) (*proc, error) {
	return m.start("udhcpc", "-i", iface, "-f", "-s", "/usr/libexec/keyhole/udhcpc.sh",
		"-x", "hostname:"+hostname, "-t", "4", "-T", "3", "-A", "8")
}
