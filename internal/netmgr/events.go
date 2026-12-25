package netmgr

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The manager looks at everything it is responsible for now and then, but
// mostly it waits to be told that something changed: by the kernel, by the
// programs it runs, or by the settings.
const (
	calm    = 10 * time.Second // between looks while nothing happens
	watched = 4 * time.Second  // while someone has the page open
	lively  = 15 * time.Second // how long after a change others may follow
)

// Stir has the manager look again now, and keep a closer eye on things for a
// moment.
func (m *Manager) stir() {
	m.stirred.Store(time.Now().UnixNano())
	m.Apply()
}

// rest says how long the manager can wait before looking again.
func (m *Manager) rest() time.Duration {
	switch {
	case m.again:
		return 0
	case m.w.mode == "" && m.w.dev != "" || m.w.mode == joint && !m.w.awaySince.IsZero():
		return time.Second
	case time.Since(time.Unix(0, m.stirred.Load())) < lively:
		return 2 * time.Second
	case time.Now().Unix()-m.seenAt.Load() <= 20:
		return watched
	}
	return calm
}

// link is a network interface: a radio, or an adapter with a socket for a cable.
type link struct {
	name    string
	radio   bool
	phy     int  // which radio
	carrier bool // the cable is in
}

// links lists the interfaces that matter. Finding them takes longer than the
// rest of a look put together, so that is only done after the kernel said that
// something changed, and every minute to be sure.
func (m *Manager) links() []link {
	if m.linksKnown.Swap(m.linksHeard.Load()) && time.Since(m.linksAt) < time.Minute {
		return m.linkList
	}
	m.linksAt, m.linkList = time.Now(), readLinks(netDir)
	return m.linkList
}

const netDir = "/sys/class/net"

func readLinks(dir string) []link {
	var all []link
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		l := link{name: e.Name()}
		at := filepath.Join(dir, l.name)
		if n, err := strconv.Atoi(readTrim(at + "/phy80211/index")); err == nil {
			l.radio, l.phy = true, n
		} else if _, err := os.Stat(at + "/device"); err != nil || readTrim(at+"/type") != "1" {
			continue // not hardware
		} else if p, _ := os.Readlink(at); strings.Contains(p, "/gadget") {
			continue // the other end of the USB cable is a computer
		}
		l.carrier = readTrim(at+"/carrier") == "1"
		all = append(all, l)
	}
	return all
}

// watchLinks hears from the kernel when an interface comes, goes, gets a
// cable or gets an address.
func (m *Manager) watchLinks(ctx context.Context) {
	const linkChanges, addressChanges = 1, 0x10 // RTMGRP_LINK, RTMGRP_IPV4_IFADDR
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, syscall.NETLINK_ROUTE)
	if err == nil {
		err = syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK, Groups: linkChanges | addressChanges})
	}
	if err != nil {
		log.Printf("network changes: %v", err) // the regular looks will have to do
		return
	}
	f := os.NewFile(uintptr(fd), "netlink")
	defer f.Close()
	m.linksHeard.Store(true)
	defer m.linksHeard.Store(false)
	b := make([]byte, 8<<10)
	for ctx.Err() == nil {
		if _, err := f.Read(b); err != nil && !errors.Is(err, syscall.ENOBUFS) { // that one means there were too many to keep
			return
		}
		m.linksKnown.Store(false)
		// They come in bunches. One look is enough for all of them.
		time.Sleep(300 * time.Millisecond)
		for err := error(nil); err == nil; {
			_ = f.SetReadDeadline(time.Now())
			_, err = f.Read(b)
		}
		m.linksKnown.Store(false)
		_ = f.SetReadDeadline(time.Time{})
		m.stir()
	}
}

// Kernel hears what the kernel says, to notice when the Wi-Fi chip's own
// program dies.
func (m *Manager) Kernel(line string) {
	if strings.Contains(line, "brcmf_fw_crashed") || strings.Contains(line, "Firmware has halted or crashed") {
		m.crashed.Store(true)
		m.stir()
	}
}

// matters picks out what hostapd and wpa_supplicant say that needs a look.
func matters(line string) bool {
	for _, s := range []string{"AP-DISABLED", "INTERFACE-DISABLED", "CTRL-EVENT-TERMINATING", "CTRL-EVENT-CONNECTED", "CTRL-EVENT-DISCONNECTED",
		"CTRL-EVENT-SSID-TEMP-DISABLED", "CHANNEL-SWITCH", "pre-shared key may be incorrect"} {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}
