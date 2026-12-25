package netmgr

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"
)

// tailnetIface is the interface Tailscale adds.
const tailnetIface = "tailscale0"

// ruleset is what the firewall depends on.
type ruleset struct {
	uplinks, own    []string
	share, allowLAN bool
	tailnet         string // set when devices on Keyhole's networks may use it
	gate            string // set when the tailnet may use the networks Keyhole is on
}

// rules builds the firewall. Keyhole's own networks can reach it freely.
// Networks it merely joins can't, unless the owner allows it. Who may reach it
// over the tailnet is up to the tailnet's own rules.
func rules(r ruleset) string {
	uplinks, own, allowLAN := r.uplinks, r.own, r.allowLAN
	var out []string // where devices on Keyhole's networks may go
	if r.share {
		out = append(out, uplinks...)
	}
	if r.tailnet != "" {
		out = append(out, r.tailnet)
	}
	quote := func(l []string) string {
		q := make([]string, len(l))
		for i, s := range l {
			q[i] = fmt.Sprintf("%q", s)
		}
		sort.Strings(q)
		return "{ " + strings.Join(q, ", ") + " }"
	}
	var b strings.Builder
	b.WriteString("table inet keyhole\ndelete table inet keyhole\ntable inet keyhole {\n")
	b.WriteString("\tchain input {\n\t\ttype filter hook input priority 0; policy accept;\n")
	if len(uplinks) > 0 && !allowLAN {
		fmt.Fprintf(&b, "\t\tiifname %s jump joined\n", quote(uplinks))
	}
	b.WriteString("\t}\n")
	if len(uplinks) > 0 && !allowLAN {
		b.WriteString("\tchain joined {\n" +
			"\t\tct state established,related accept\n" +
			"\t\tudp sport 67 udp dport 68 accept\n" +
			"\t\ticmp type echo-request accept\n" +
			"\t\tdrop\n\t}\n")
	}
	b.WriteString("\tchain forward {\n\t\ttype filter hook forward priority 0; policy drop;\n")
	nat := len(out) > 0 && len(own) > 0
	near := append(append([]string{}, uplinks...), own...) // where the tailnet may go
	gate := r.gate != "" && len(near) > 0
	if nat || gate {
		b.WriteString("\t\tct state established,related accept\n")
	}
	if r.tailnet != "" || gate {
		// The tunnel takes smaller packets than either side expects, and not
		// every network says so when one doesn't fit.
		fmt.Fprintf(&b, "\t\toifname %q tcp flags syn tcp option maxseg size set rt mtu\n", tailnetIface)
		fmt.Fprintf(&b, "\t\tiifname %q tcp flags syn tcp option maxseg size > 1240 tcp option maxseg size set 1240\n", tailnetIface)
	}
	if nat {
		fmt.Fprintf(&b, "\t\tiifname %s oifname %s accept\n", quote(own), quote(out))
	}
	if gate {
		fmt.Fprintf(&b, "\t\tiifname %q oifname %s accept\n", r.gate, quote(near))
	}
	b.WriteString("\t}\n")
	if nat || gate {
		b.WriteString("\tchain postrouting {\n\t\ttype nat hook postrouting priority 100;\n")
		if nat {
			fmt.Fprintf(&b, "\t\toifname %s masquerade\n", quote(out))
		}
		if gate { // devices there don't know the tailnet's addresses
			fmt.Fprintf(&b, "\t\tip saddr 100.64.0.0/10 oifname %s masquerade\n", quote(near))
		}
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// firewall applies rules when they change.
type firewall struct {
	applied string
	nextTry time.Time
}

func (f *firewall) apply(r ruleset) {
	want := rules(r)
	if want == f.applied || time.Now().Before(f.nextTry) {
		return
	}
	forward := "0"
	if _, err := runIn(want, 20*time.Second, "nft", "-f", "-"); err != nil {
		log.Printf("firewall: %v", err)
		f.applied, f.nextTry = "", time.Now().Add(30*time.Second)
	} else {
		f.applied = want
		if r.share && len(r.uplinks) > 0 || r.tailnet != "" || r.gate != "" {
			forward = "1"
		}
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte(forward), 0o644); err != nil {
		log.Printf("firewall: %v", err)
	}
}
