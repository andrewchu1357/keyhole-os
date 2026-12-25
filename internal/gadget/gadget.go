// Package gadget decides what the Pi's USB port looks like to a computer at
// the other end of the cable: a network adapter, a keyboard, a drive, or any
// of them together.
package gadget

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"keyhole/internal/config"
)

const (
	base    = "/sys/kernel/config/usb_gadget/keyhole"
	network = "ncm.usb0"
	keys    = "hid.usb0"
	storage = "mass_storage.usb0"
	// MountName is where the drive shows up in Files while Keyhole has it.
	MountName = "USB drive"
	reserve   = 100 << 20 // left free on the card
)

// Port is the USB data port.
type Port struct {
	Serial string
	Data   string      // folder on the card for the drive
	Files  string      // the owner's files
	Only   func() bool // the cable is the only way in, so the network can't be switched off

	mu    sync.Mutex
	udc   string
	iface string
	parts string // what is plugged together now
	kbd   int    // open keyboard, or 0
	note  string // what went wrong last
}

// Status is for the page.
type Status struct {
	Present  bool   `json:"present"`
	Network  bool   `json:"network"`
	Fixed    bool   `json:"fixed"` // the network can't be switched off
	Keyboard bool   `json:"keyboard"`
	Layout   string `json:"layout"`
	Drive    string `json:"drive"`
	Image    string `json:"image"`
	Here     bool   `json:"here"` // Keyhole has the drive, not the computer
	Size     int64  `json:"size"` // of the drive; 0 if there is none yet
	Free     int64  `json:"free"` // room for a new one
	Note     string `json:"note"`
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

func write(p, v string) error { return os.WriteFile(filepath.Join(base, p), []byte(v), 0o644) }

func quiet(name string, args ...string) { _ = exec.Command(name, args...).Run() }

// Start sets the port up and returns the name of its network interface, or ""
// when this board's port can't do any of this.
func (p *Port) Start(c config.USB) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	udcs, _ := os.ReadDir("/sys/class/udc")
	if len(udcs) == 0 {
		quiet("modprobe", "dwc2")
		if udcs, _ = os.ReadDir("/sys/class/udc"); len(udcs) == 0 {
			return ""
		}
	}
	p.udc = udcs[0].Name()
	quiet("modprobe", "-a", "libcomposite", "usb_f_ncm")
	if _, err := os.Stat("/sys/kernel/config/usb_gadget"); err != nil {
		quiet("mount", "-t", "configfs", "none", "/sys/kernel/config")
	}
	for _, d := range []string{"strings/0x409", "configs/c.1/strings/0x409", "functions/" + network} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			log.Printf("usb: %v", err)
			return ""
		}
	}
	if read(base+"/UDC") != "" { // it survived Keyhole being restarted
		p.parts = p.linked()
	} else {
		p.describe()
	}
	p.apply(c)
	p.iface = read(base + "/functions/" + network + "/ifname")
	if p.iface == "" || strings.Contains(p.iface, "%") {
		p.iface = "usb0"
	}
	if read(base+"/UDC") == "" {
		return ""
	}
	return p.iface
}

// describe fills in everything that never changes.
func (p *Port) describe() {
	// Fixed addresses keep the computer from seeing a "new" adapter each time.
	h := sha256.Sum256([]byte("keyhole-usb-" + p.Serial))
	mac := func(first byte, b []byte) string {
		return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", first, b[0], b[1], b[2], b[3], b[4])
	}
	for _, s := range []struct{ path, val string }{
		{"idVendor", "0x1d6b"}, // Linux Foundation
		{"idProduct", "0x0104"},
		{"bcdUSB", "0x0200"},
		{"bDeviceClass", "0xEF"},
		{"bDeviceSubClass", "0x02"},
		{"bDeviceProtocol", "0x01"},
		{"strings/0x409/manufacturer", "Keyhole OS"},
		{"strings/0x409/product", "Keyhole"},
		{"strings/0x409/serialnumber", cmp.Or(p.Serial, "0")}, // the kernel refuses an empty one
		{"configs/c.1/MaxPower", "500"},
		{"configs/c.1/strings/0x409/configuration", "Keyhole"},
		{"functions/" + network + "/dev_addr", mac(0x02, h[0:])},
		{"functions/" + network + "/host_addr", mac(0x06, h[8:])},
		// These let Windows 11 pick its built-in driver by itself.
		{"os_desc/use", "1"},
		{"os_desc/b_vendor_code", "0xcd"},
		{"os_desc/qw_sign", "MSFT100"},
		{"functions/" + network + "/os_desc/interface.ncm/compatible_id", "WINNCM"},
	} {
		if err := write(s.path, s.val); err != nil {
			log.Printf("usb: %s: %v", s.path, err)
		}
	}
	_ = os.Symlink(base+"/configs/c.1", base+"/os_desc/c.1")
}

func (p *Port) linked() string {
	var l []string
	for _, f := range []string{network, keys, storage} {
		if _, err := os.Lstat(base + "/configs/c.1/" + f); err == nil {
			if f == storage && read(base+"/functions/"+storage+"/lun.0/cdrom") == "1" {
				f += "+cd"
			}
			l = append(l, f)
		}
	}
	return strings.Join(l, " ")
}

// want lists the parts the settings ask for.
func (p *Port) want(c config.USB, m medium) string {
	var l []string
	if !c.NoNetwork || p.Only == nil || p.Only() {
		l = append(l, network)
	}
	if c.Keyboard {
		l = append(l, keys)
	}
	if c.Drive != "" {
		f := storage
		if m.cd {
			f += "+cd"
		}
		l = append(l, f)
	}
	return strings.Join(l, " ")
}

// Apply brings the port in line with the settings. A computer sees the cable
// being pulled and put back when the parts change.
func (p *Port) Apply(c config.USB) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.udc == "" {
		return config.ErrInvalid("This board's USB port can't do that.")
	}
	p.apply(c)
	if p.note != "" {
		return config.ErrInvalid(p.note)
	}
	return nil
}

func (p *Port) apply(c config.USB) {
	p.note = ""
	m := p.medium(c)
	if want := p.want(c, m); want != p.parts || read(base+"/UDC") == "" && want != "" {
		p.rebuild(want, m)
	} else if c.Drive != "" {
		if err := insert(m); err != nil {
			p.fail("The drive couldn't be changed.", err)
		}
	}
	p.mount(c, m)
}

func (p *Port) fail(why string, err error) {
	log.Printf("usb: %v", err)
	if p.note == "" {
		p.note = why
	}
}

func (p *Port) rebuild(want string, m medium) {
	if p.kbd != 0 {
		syscall.Close(p.kbd)
		p.kbd = 0
	}
	if read(base+"/UDC") != "" {
		if err := write("UDC", "\n"); err != nil {
			log.Printf("usb: %v", err)
		}
	}
	for _, f := range []string{network, keys, storage} {
		os.Remove(base + "/configs/c.1/" + f)
	}
	os.Remove(base + "/functions/" + storage) // so nothing is left over from another kind of drive
	p.parts = want
	bits := 0
	for _, f := range strings.Fields(want) {
		f, cd := strings.CutSuffix(f, "+cd")
		if err := p.make(f, m); err != nil {
			p.fail(map[string]string{keys: "The keyboard couldn't be set up.", storage: "The drive couldn't be set up."}[f], fmt.Errorf("%s: %w", f, err))
			continue
		}
		if err := os.Symlink(base+"/functions/"+f, base+"/configs/c.1/"+f); err != nil {
			p.fail("The USB port couldn't be set up like that.", err)
		}
		bits |= map[string]int{network: 1, keys: 2, storage: 4}[f]
		if cd {
			bits |= 8
		}
	}
	// Windows remembers what it learned about a device by its version number.
	_ = write("bcdDevice", fmt.Sprintf("0x01%02x", bits))
	if bits == 0 {
		return
	}
	if err := write("UDC", p.udc); err != nil {
		p.fail("The USB port doesn't have room for all of these together.", err)
		if want != network { // never lose the way in
			p.rebuildNetworkOnly()
		}
		return
	}
	log.Printf("usb: ready as %s", words(want))
}

func (p *Port) rebuildNetworkOnly() {
	for _, f := range []string{keys, storage} {
		os.Remove(base + "/configs/c.1/" + f)
	}
	p.parts = network
	_ = os.Symlink(base+"/functions/"+network, base+"/configs/c.1/"+network)
	_ = write("bcdDevice", "0x0101")
	if err := write("UDC", p.udc); err != nil {
		log.Printf("usb: %v", err)
	}
}

func words(parts string) string {
	var l []string
	for _, f := range strings.Fields(parts) {
		l = append(l, map[string]string{network: "a network adapter", keys: "a keyboard", storage: "a drive", storage + "+cd": "a CD drive"}[f])
	}
	return strings.Join(l, " and ")
}

func (p *Port) make(f string, m medium) error {
	dir := base + "/functions/" + f
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	set := func(name string, val []byte) error {
		if read(dir+"/"+name) == string(val) {
			return nil
		}
		return os.WriteFile(dir+"/"+name, val, 0o644)
	}
	switch f {
	case keys:
		if len(read(dir+"/report_desc")) > 0 {
			return nil
		}
		for _, s := range []struct {
			name string
			val  []byte
		}{{"protocol", []byte("1")}, {"subclass", []byte("1")}, {"report_length", []byte("8")}, {"no_out_endpoint", []byte("1")}, {"report_desc", reportDesc}} {
			if err := set(s.name, s.val); err != nil && s.name != "no_out_endpoint" {
				return fmt.Errorf("%s: %w", s.name, err)
			}
		}
	case storage:
		_ = set("stall", []byte("0")) // the Pi's USB hardware gets stuck otherwise
		_ = set("lun.0/removable", []byte("1"))
		_ = set("lun.0/inquiry_string", []byte(fmt.Sprintf("%-8s%-16s%s", "Keyhole", "Drive", "0100")))
		return insert(m)
	}
	return nil
}

// Status describes the port.
func (p *Port) Status(c config.USB) Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	only := p.Only == nil || p.Only()
	s := Status{Present: p.udc != "", Network: !c.NoNetwork || only, Fixed: only, Keyboard: c.Keyboard, Layout: cmp.Or(c.Layout, "us"),
		Drive: c.Drive, Image: c.Image, Here: c.Here, Note: p.note}
	if st, err := os.Stat(p.driveFile()); err == nil {
		s.Size = st.Size()
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(p.Data, &fs) == nil {
		s.Free = max(0, int64(fs.Bavail)*int64(fs.Bsize)-reserve)
	}
	return s
}

// Networked reports whether the port is a network adapter right now.
func (p *Port) Networked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Contains(p.parts, network)
}
