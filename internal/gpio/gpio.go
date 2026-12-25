// Package gpio drives the 40-pin header through the kernel's GPIO device.
package gpio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"keyhole/internal/config"
)

// Kernel interface: include/uapi/linux/gpio.h, version 2.
const (
	ioctlLineInfo  = 0xc100b405 // struct gpio_v2_line_info, 256 bytes
	ioctlGetLine   = 0xc250b407 // struct gpio_v2_line_request, 592 bytes
	ioctlSetConfig = 0xc110b40d // struct gpio_v2_line_config, 272 bytes
	ioctlGetValues = 0xc010b40e // struct gpio_v2_line_values, 16 bytes
	ioctlSetValues = 0xc010b40f

	flagUsed     = 1 << 0
	flagInput    = 1 << 2
	flagOutput   = 1 << 3
	flagRising   = 1 << 4
	flagFalling  = 1 << 5
	flagPullUp   = 1 << 8
	flagPullDown = 1 << 9
	flagNoPull   = 1 << 10

	attrOutput = 2 // initial output values
)

// Usable header pins, by BCM number. 0 and 1 are reserved for add-on boards
// to identify themselves; 28 and up are wired inside the Pi.
const (
	First = 2
	Last  = 27
)

// Pin is a pin's state for the web page.
type Pin struct {
	BCM   int    `json:"bcm"`
	Mode  string `json:"mode"` // "", "in", "out", or "busy" when the system is using it
	Pull  string `json:"pull,omitempty"`
	High  bool   `json:"high"`
	Owner string `json:"owner,omitempty"`
}

// Header is the set of pins. Pins stay claimed while in use, so outputs hold
// their level.
type Header struct {
	// Taken says what else on the board has been given a pin, or "".
	Taken func(bcm int) string

	chip *os.File
	mu   sync.Mutex
	held map[int]*held

	watchers map[string]watcher
	edges    int // whether the kernel is known to report changes
	reports  int // how many it has sent
	glancing chan struct{}
	now      chan struct{} // tells the one who glances not to wait
}

type held struct {
	fd  int
	cfg config.Pin

	events *os.File  // tells when an input changes, if anyone wants to know
	loud   time.Time // it changes all the time; don't listen until then
	last   bool      // the level at the latest glance
}

// ErrNoHeader is returned on hardware without pins.
var ErrNoHeader = config.ErrInvalid("The pins aren't available on this board.")

// Open finds the header.
func Open() (*Header, error) { return open("/dev/gpiochip0") }

func open(chip string) (*Header, error) {
	f, err := os.OpenFile(chip, os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return &Header{chip: f, held: map[int]*held{}, now: make(chan struct{}, 1)}, nil
}

func ioctl(fd uintptr, req uintptr, b []byte) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&b[0])))
	if e != 0 {
		return e
	}
	return nil
}

var le = binary.LittleEndian

// Set puts a pin to use, changes it, or releases it when c.Mode is "".
func (h *Header) Set(bcm int, c config.Pin) error {
	if h == nil {
		return ErrNoHeader
	}
	if bcm < First || bcm > Last {
		return config.ErrInvalid(fmt.Sprintf("GPIO %d can't be used.", bcm))
	}
	// Refuse nonsense before letting go of what the pin is doing now.
	if c.Mode != "" && c.Mode != "in" && c.Mode != "out" {
		return config.ErrInvalid("A pin is either an input or an output.")
	}
	if c.Mode == "in" && c.Pull != "" && c.Pull != "none" && c.Pull != "up" && c.Pull != "down" {
		return config.ErrInvalid("Pull has to be up, down or none.")
	}
	if c.Mode != "" && h.Taken != nil {
		if by := h.Taken(bcm); by != "" {
			return config.ErrInvalid(fmt.Sprintf("GPIO %d is used by %s. Change that on the Sensors page first.", bcm, by))
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := h.held[bcm]
	defer h.tell(bcm)
	if cur != nil && cur.cfg.Mode == "out" && c.Mode == "out" { // no glitch when only the level changes
		if err := setValue(cur.fd, c.High); err != nil {
			return err
		}
		cur.cfg = c
		return nil
	}
	if cur != nil {
		cur.deafen()
		syscall.Close(cur.fd)
		delete(h.held, bcm)
	}
	if c.Mode == "" {
		return nil
	}
	b := make([]byte, 592)
	le.PutUint32(b[0:], uint32(bcm))
	copy(b[256:287], "keyhole")
	const cfgAt = 288
	var flags uint64
	switch c.Mode {
	case "out":
		flags = flagOutput
		le.PutUint32(b[cfgAt+8:], 1)           // one attribute
		le.PutUint32(b[cfgAt+32:], attrOutput) // attrs[0].attr.id
		if c.High {
			le.PutUint64(b[cfgAt+40:], 1) // attrs[0].attr.values
		}
		le.PutUint64(b[cfgAt+48:], 1) // attrs[0].mask
	case "in":
		flags = inputFlags(c.Pull)
	}
	le.PutUint64(b[cfgAt:], flags)
	le.PutUint32(b[560:], 1) // num_lines
	if err := ioctl(h.chip.Fd(), ioctlGetLine, b); err != nil {
		if errors.Is(err, syscall.EBUSY) {
			return config.ErrInvalid(fmt.Sprintf("GPIO %d is already being used by the system.", bcm))
		}
		return fmt.Errorf("gpio %d: %w", bcm, err)
	}
	h.held[bcm] = &held{fd: int(int32(le.Uint32(b[588:]))), cfg: c}
	h.listen()
	h.glanceNow()
	return nil
}

func inputFlags(pull string) uint64 {
	switch pull {
	case "up":
		return flagInput | flagPullUp
	case "down":
		return flagInput | flagPullDown
	}
	return flagInput | flagNoPull
}

func setValue(fd int, high bool) error {
	b := make([]byte, 16)
	if high {
		b[0] = 1
	}
	b[8] = 1
	return ioctl(uintptr(fd), ioctlSetValues, b)
}

func getValue(fd int) (bool, error) {
	b := make([]byte, 16)
	b[8] = 1
	err := ioctl(uintptr(fd), ioctlGetValues, b)
	return b[0]&1 != 0, err
}

// Level reads a pin that is in use, quickly. ok is false when it isn't.
func (h *Header) Level(bcm int) (high, ok bool) {
	if h == nil {
		return false, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.held[bcm]
	if c == nil {
		return false, false
	}
	high, err := getValue(c.fd)
	return high, err == nil
}

// InUse counts the pins set up here or by scripts.
func (h *Header) InUse() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.held)
}

// Get reads one pin.
func (h *Header) Get(bcm int) (Pin, error) {
	if h == nil {
		return Pin{}, ErrNoHeader
	}
	if bcm < First || bcm > Last {
		return Pin{}, config.ErrInvalid(fmt.Sprintf("GPIO %d can't be used.", bcm))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.get(bcm)
}

func (h *Header) get(bcm int) (Pin, error) {
	p := Pin{BCM: bcm}
	if c := h.held[bcm]; c != nil {
		p.Mode, p.Pull = c.cfg.Mode, c.cfg.Pull
		var err error
		p.High, err = getValue(c.fd)
		return p, err
	}
	if h.Taken != nil {
		if by := h.Taken(bcm); by != "" {
			p.Mode, p.Owner = "busy", by
			return p, nil
		}
	}
	b := make([]byte, 256)
	le.PutUint32(b[64:], uint32(bcm))
	if err := ioctl(h.chip.Fd(), ioctlLineInfo, b); err != nil {
		return p, err
	}
	if le.Uint64(b[72:])&flagUsed != 0 {
		p.Mode, p.Owner = "busy", strings.TrimRight(string(b[32:64]), "\x00")
	}
	return p, nil
}

// All reads every usable pin.
func (h *Header) All() ([]Pin, error) {
	if h == nil {
		return []Pin{}, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Pin, 0, Last-First+1)
	for i := First; i <= Last; i++ {
		p, err := h.get(i)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
