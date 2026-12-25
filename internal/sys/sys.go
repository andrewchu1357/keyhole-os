// Package sys deals with the machine itself: what board it is, how it is
// doing, its status light, its clock, and turning it off safely.
package sys

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"keyhole/internal/logbuf"
)

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

// Board identifies the hardware.
type Board struct {
	Model  string `json:"model"`
	Kind   string `json:"kind"` // zero, zero-w or zero-2-w; picks the drawing in the web page
	Serial string `json:"-"`
	Radio  bool   `json:"radio"`
}

// Detect reads the board's identity from the firmware's device tree.
func Detect() Board {
	b := Board{Model: read("/proc/device-tree/model"), Serial: read("/proc/device-tree/serial-number")}
	if b.Model == "" {
		b.Model = "Unknown board"
	}
	b.Kind = kindOf(b.Model)
	b.Radio = b.Kind != "zero"
	if b.Serial == "" || strings.Trim(b.Serial, "0") == "" {
		b.Serial = read("/sys/class/net/wlan0/address")
	}
	return b
}

func kindOf(model string) string {
	switch {
	case strings.Contains(model, "Zero 2"):
		return "zero-2-w"
	case strings.Contains(model, "Zero W"):
		return "zero-w"
	}
	return "zero"
}

// Suffix is a short id used in the first-start network name.
func (b Board) Suffix() string {
	s := strings.ToUpper(strings.ReplaceAll(b.Serial, ":", ""))
	if len(s) < 4 {
		return "0000"
	}
	return s[len(s)-4:]
}

// Health is a snapshot of how the machine is doing.
type Health struct {
	CPU       int     `json:"cpu"` // percent
	Cores     int     `json:"cores"`
	MHz       int     `json:"mhz"`
	Temp      float64 `json:"temp"` // Celsius; 0 if unknown
	MemUsed   uint64  `json:"memUsed"`
	MemTotal  uint64  `json:"memTotal"`
	DiskFree  uint64  `json:"diskFree"`
	DiskTotal uint64  `json:"diskTotal"`
	Uptime    int64   `json:"uptime"`
	WeakPower bool    `json:"weakPower"` // the supply is sagging now
	HadWeak   bool    `json:"hadWeak"`   // ...or has since start
	Hot       bool    `json:"hot"`       // slowed down to cool off
}

// Meter measures Health. CPU use is the average since the previous reading.
type Meter struct {
	Data string // where the owner's files are kept

	mu          sync.Mutex
	last        time.Time
	h           Health
	busy, total uint64
	sagging     bool      // the supply is too weak now
	weak        time.Time // when that began or ended
	hadWeak     bool
}

// Read returns current health, reusing a reading less than a second old.
func (m *Meter) Read() Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.last) < time.Second {
		return m.h
	}
	m.last = time.Now()
	h := &m.h

	stat := read("/proc/stat")
	line, _, _ := strings.Cut(stat, "\n")
	var busy, total uint64
	for i, f := range strings.Fields(line) {
		if i == 0 || i > 8 {
			continue
		}
		n, _ := strconv.ParseUint(f, 10, 64)
		total += n
		if i != 4 && i != 5 { // idle, waiting on the card
			busy += n
		}
	}
	if d := total - m.total; m.total > 0 && total > m.total && busy >= m.busy {
		h.CPU = int((busy - m.busy) * 100 / d)
	}
	m.busy, m.total = busy, total
	h.Cores = strings.Count(stat, "\ncpu")
	khz, _ := strconv.Atoi(read("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq"))
	h.MHz = khz / 1000
	t, _ := strconv.Atoi(read("/sys/class/thermal/thermal_zone0/temp"))
	h.Temp = float64(t/100) / 10

	mem := read("/proc/meminfo")
	h.MemTotal = memory(mem, "MemTotal:")
	h.MemUsed = h.MemTotal - min(memory(mem, "MemAvailable:"), h.MemTotal)

	var fs syscall.Statfs_t
	if syscall.Statfs(m.Data, &fs) == nil {
		h.DiskTotal = fs.Blocks * uint64(fs.Bsize)
		h.DiskFree = fs.Bavail * uint64(fs.Bsize)
	}
	up, _, _ := strings.Cut(read("/proc/uptime"), ".")
	h.Uptime, _ = strconv.ParseInt(up, 10, 64)

	// Keep saying so for a moment, as a dip is easily shorter than the time
	// between two looks at the page.
	h.WeakPower, h.HadWeak = m.sagging || m.hadWeak && time.Since(m.weak) < 6*time.Second, m.hadWeak
	h.Hot = h.Temp >= 80 // where the firmware starts slowing these boards down
	return *h
}

// memory finds a line of /proc/meminfo, in bytes.
func memory(all, name string) uint64 {
	_, rest, _ := strings.Cut(all, name)
	line, _, _ := strings.Cut(rest, "\n")
	n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(line), " kB"), 10, 64)
	return n * 1024
}

// Kernel hears what the kernel has to say, for when it says that the supply
// can't keep up. Most dips are over long before anyone opens the page.
func (m *Meter) Kernel(line string) {
	low := strings.Contains(line, "ndervoltage detected!")
	if !low && !strings.Contains(line, "oltage normalised") {
		return
	}
	m.mu.Lock()
	first := low && !m.hadWeak
	if low {
		m.hadWeak = true
	}
	m.sagging, m.weak = low, time.Now()
	m.mu.Unlock()
	if first {
		log.Print("power: the supply can't keep up")
	}
}

// WatchKernel passes on what the kernel says, beginning with everything since
// it started. old is true for what it said before Keyhole was running.
func WatchKernel(ctx context.Context, heard func(line string, old bool)) {
	f, err := os.Open("/dev/kmsg")
	if err != nil {
		log.Printf("kernel messages: %v", err)
		return
	}
	defer f.Close()
	began := logbuf.Uptime()
	b := make([]byte, 8<<10)
	for ctx.Err() == nil {
		n, err := f.Read(b)                // one message
		if errors.Is(err, syscall.EPIPE) { // fell behind; carry on from here
			continue
		}
		if err != nil {
			return
		}
		at, text, ok := kernelLine(string(b[:n]))
		if ok {
			heard(text, at < began)
		}
	}
}

// kernelLine takes a message apart: "6,339,5140900,-;text", with the time in
// microseconds.
func kernelLine(s string) (at time.Duration, text string, ok bool) {
	head, text, ok := strings.Cut(s, ";")
	f := strings.Split(head, ",")
	if !ok || len(f) < 3 {
		return 0, "", false
	}
	us, err := strconv.ParseInt(f[2], 10, 64)
	text, _, _ = strings.Cut(text, "\n")
	return time.Duration(us) * time.Microsecond, text, err == nil
}

// Light is the Pi's green activity light, the only thing on the board that
// can say anything.
type Light struct {
	mu  sync.Mutex
	now string
	dir string
}

// Patterns for Light.Show.
const (
	LightOn      = "on"      // ready
	LightWaiting = "waiting" // slow blink: waiting to be set up
	LightTrouble = "trouble" // double beat: something needs attention
	LightOff     = "off"
)

// Show changes the pattern.
func (l *Light) Show(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p == l.now {
		return
	}
	if l.dir == "" {
		for _, d := range []string{"/sys/class/leds/ACT", "/sys/class/leds/led0"} {
			if _, err := os.Stat(d); err == nil {
				l.dir = d
			}
		}
		if l.dir == "" {
			return
		}
	}
	l.now = p
	set := func(f, v string) { _ = os.WriteFile(filepath.Join(l.dir, f), []byte(v), 0o644) }
	switch p {
	case LightWaiting:
		set("trigger", "timer")
		set("delay_on", "900")
		set("delay_off", "900")
	case LightTrouble:
		set("trigger", "heartbeat")
	case LightOff:
		set("trigger", "none")
		set("brightness", "0")
	default:
		set("trigger", "none")
		set("brightness", "1")
	}
}

// Clock keeps time on a board with no battery-backed clock.
type Clock struct {
	Path  string // remembers roughly when we last ran
	Moved func() // told when the clock has been set
	mu    sync.Mutex
	exact bool      // set from the internet
	set   time.Time // when it was last set by something that knows the time
}

// Restore moves the clock forward to the last known time at start-up.
func (c *Clock) Restore() {
	if st, err := os.Stat(c.Path); err == nil && st.ModTime().After(time.Now()) {
		_ = setTime(st.ModTime())
	}
}

// Remember saves the current time.
func (c *Clock) Remember() {
	_ = os.WriteFile(c.Path, nil, 0o600)
	now := time.Now()
	_ = os.Chtimes(c.Path, now, now)
}

// FromInternet sets the clock from a time server and reports if it moved.
func (c *Clock) FromInternet(t time.Time) bool {
	c.mu.Lock()
	c.exact, c.set = true, time.Now()
	c.mu.Unlock()
	return c.adjust(t, 500*time.Millisecond)
}

// FromBrowser sets the clock from the owner's phone or computer, unless a
// better source has already been used.
func (c *Clock) FromBrowser(t time.Time) bool {
	c.mu.Lock()
	exact := c.exact
	c.mu.Unlock()
	if exact || t.Year() < 2026 || t.Year() > 2100 {
		return false
	}
	moved := c.adjust(t, 5*time.Second)
	c.mu.Lock()
	c.set = time.Now()
	c.mu.Unlock()
	return moved
}

// Trusted reports whether someone who knows the time has set the clock lately.
// After a day a clock module is the better one, as most drift less than a Pi.
func (c *Clock) Trusted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.set.IsZero() && time.Since(c.set) < 24*time.Hour
}

// FromModule sets the clock from a chip with a battery, until something
// better comes along.
func (c *Clock) FromModule(t time.Time) bool {
	if c.Trusted() {
		return false
	}
	return c.adjust(t.Add(500*time.Millisecond), 1500*time.Millisecond) // it only counts whole seconds
}

func (c *Clock) adjust(t time.Time, slack time.Duration) bool {
	if d := time.Until(t); d < slack && d > -slack {
		return false
	}
	if err := setTime(t); err != nil {
		log.Printf("clock: %v", err)
		return false
	}
	c.Remember()
	if c.Moved != nil {
		c.Moved()
	}
	return true
}

func setTime(t time.Time) error {
	tv := syscall.NsecToTimeval(t.UnixNano())
	return syscall.Settimeofday(&tv)
}

// Power restarts or switches off the machine, saving everything first.
type Power struct {
	Data   string
	Before func() // stop programs, save logs
	once   sync.Once
}

const (
	bootMagic1  = 0xfee1dead
	bootMagic2  = 672274793
	cmdRestart2 = 0xa1b2c3d4
	cmdPowerOff = 0x4321fedc
)

// Off powers down.
func (p *Power) Off() { p.end(cmdPowerOff, "") }

// Restart reboots.
func (p *Power) Restart() { p.end(cmdRestart2, "") }

// TryUpdate reboots into tryboot.txt once. If the new version doesn't work
// out, any later restart goes back to config.txt and the old version.
func (p *Power) TryUpdate() { p.end(cmdRestart2, "0 tryboot") }

func (p *Power) end(cmd uintptr, arg string) {
	p.once.Do(func() {
		log.Printf("power: going down (%s)", map[uintptr]string{cmdRestart2: "restart " + arg, cmdPowerOff: "off"}[cmd])
		if p.Before != nil {
			p.Before()
		}
		syscall.Sync()
		if err := syscall.Mount("", p.Data, "", syscall.MS_REMOUNT|syscall.MS_RDONLY, ""); err != nil {
			// Something still has a file open. Ask the kernel to close up everything.
			_ = os.WriteFile("/proc/sysrq-trigger", []byte("u"), 0o200)
			time.Sleep(time.Second)
		}
		syscall.Sync()
		a := append([]byte(arg), 0)
		_, _, e := syscall.Syscall6(syscall.SYS_REBOOT, bootMagic1, bootMagic2, cmd, uintptr(unsafe.Pointer(&a[0])), 0, 0)
		log.Printf("power: %v", e)
		_ = exec.Command("reboot", "-f").Run()
	})
}

// Watchdog has the hardware restart the board if this process stops feeding
// it, so a frozen Keyhole comes back without anyone pulling the plug.
func Watchdog(stop <-chan struct{}) {
	// Testing in an emulator: QEMU restarts the machine the moment the Pi's
	// watchdog is started, instead of counting down.
	if b, _ := os.ReadFile("/proc/cmdline"); slices.Contains(strings.Fields(string(b)), "keyhole.debug") {
		log.Print("watchdog: left off, because this is a test")
		return
	}
	f, err := os.OpenFile("/dev/watchdog", os.O_WRONLY, 0)
	if err != nil {
		log.Printf("watchdog: not available (%v)", err)
		return
	}
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	for {
		if _, err := f.Write([]byte{0}); err != nil {
			log.Printf("watchdog: %v", err)
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// WithBoot makes the boot partition writable while fn runs. It is read-only
// the rest of the time so pulling the plug can't damage it.
func WithBoot(boot string, fn func() error) error {
	bootMu.Lock()
	defer bootMu.Unlock()
	remount := func(flags uintptr) error {
		return syscall.Mount("", boot, "", syscall.MS_REMOUNT|syscall.MS_NOATIME|flags, "")
	}
	var fs syscall.Statfs_t
	const readOnly = 1
	if err := syscall.Statfs(boot, &fs); err != nil {
		return err
	}
	if fs.Flags&readOnly != 0 {
		if err := remount(0); err != nil {
			return fmt.Errorf("opening the boot partition: %w", err)
		}
		defer func() {
			syscall.Sync()
			if err := remount(syscall.MS_RDONLY); err != nil {
				log.Printf("boot partition: %v", err)
			}
		}()
	}
	return fn()
}

var bootMu sync.Mutex

// Report leaves a readable log on the part of the SD card that any computer
// can open, for when there is no other way to find out what went wrong.
func Report(boot, why string) {
	log.Printf("report: writing keyhole-log.txt to the SD card: %s", why)
	err := WithBoot(boot, func() error {
		out, err := exec.Command("/usr/libexec/keyhole/report.sh", why).Output()
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(boot, "keyhole-log.txt"), out, 0o644)
	})
	if err != nil {
		log.Printf("report: %v", err)
	}
}
