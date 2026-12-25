package sensors

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"keyhole/internal/config"
)

// DHT11 and DHT22 sensors have a wire language of their own: Keyhole pulls the
// wire low, lets go, and the sensor answers with 40 pulses, short ones for 0
// and long ones for 1. The kernel notes when the wire changes, so this works
// even though Linux isn't quick enough to watch it.

// Kernel interface: include/uapi/linux/gpio.h, version 2.
const (
	gpioGetLine   = 0xc250b407 // struct gpio_v2_line_request, 592 bytes
	gpioSetConfig = 0xc110b40d // struct gpio_v2_line_config, 272 bytes

	lineInput   = 1 << 2
	lineOutput  = 1 << 3
	lineRising  = 1 << 4
	lineFalling = 1 << 5
	linePullUp  = 1 << 8
)

func readDHT(p config.Probe) ([]sample, error) {
	var err error
	for try := range 3 {
		if try > 0 {
			time.Sleep(2200 * time.Millisecond) // it needs a rest between readings
		}
		var ups []time.Duration
		if ups, err = pulses(p.Pin); err != nil {
			if errors.Is(err, syscall.EBUSY) {
				return nil, fmt.Errorf("GPIO %d is being used for something else", p.Pin)
			}
			continue
		}
		var s []sample
		if s, err = decodeDHT(p.Kind, ups); err == nil {
			return s, nil
		}
	}
	return nil, err
}

// pulses asks for a reading and times how long the wire stays high each time.
func pulses(pin int) ([]time.Duration, error) {
	chip, err := os.OpenFile("/dev/gpiochip0", os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer chip.Close()
	b := make([]byte, 592)
	le.PutUint32(b[0:], uint32(pin))
	copy(b[256:287], "keyhole sensor")
	le.PutUint64(b[288:], lineOutput) // low, to wake it up
	le.PutUint32(b[560:], 1)          // one line
	le.PutUint32(b[564:], 256)        // room for every change
	if err := ioctl(chip.Fd(), gpioGetLine, b); err != nil {
		return nil, err
	}
	fd := int(int32(le.Uint32(b[588:])))
	defer syscall.Close(fd)
	time.Sleep(20 * time.Millisecond)
	c := make([]byte, 272)
	le.PutUint64(c, lineInput|lineRising|lineFalling|linePullUp)
	if err := ioctl(uintptr(fd), gpioSetConfig, c); err != nil {
		return nil, err
	}
	time.Sleep(12 * time.Millisecond) // the whole answer takes 5

	_ = syscall.SetNonblock(fd, true)
	var ups []time.Duration
	var rose uint64
	ev := make([]byte, 48*64)
	for {
		n, err := syscall.Read(fd, ev)
		if n <= 0 || err != nil {
			return ups, nil
		}
		for e := ev[:n]; len(e) >= 48; e = e[48:] {
			at, id := le.Uint64(e), le.Uint32(e[8:])
			switch {
			case id == 1:
				rose = at
			case id == 2 && rose != 0:
				ups = append(ups, time.Duration(at-rose))
				rose = 0
			}
		}
	}
}

func ioctl(fd uintptr, req uintptr, b []byte) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&b[0])))
	keep(b)
	if e != 0 {
		return e
	}
	return nil
}

var errQuiet = errors.New("no answer from the sensor")

func decodeDHT(kind string, ups []time.Duration) ([]sample, error) {
	if len(ups) < 40 {
		if len(ups) < 3 {
			return nil, errQuiet
		}
		return nil, errCRC
	}
	var d [5]byte
	for i, u := range ups[len(ups)-40:] {
		if u > 48*time.Microsecond {
			d[i/8] |= 0x80 >> (i % 8)
		}
	}
	if d[0]+d[1]+d[2]+d[3] != d[4] || d == [5]byte{} {
		return nil, errCRC
	}
	var t, h float64
	if kind == "dht11" {
		h, t = float64(d[0])+float64(d[1])/10, float64(d[2])+float64(d[3]&0x7f)/10
	} else {
		h, t = float64(be.Uint16(d[:]))/10, float64(be.Uint16(d[2:])&0x7fff)/10
	}
	if d[2]&0x80 != 0 && kind != "dht11" || d[3]&0x80 != 0 && kind == "dht11" {
		t = -t
	}
	if h > 100 || t > 125 || t < -45 {
		return nil, errCRC
	}
	return []sample{temp(t), humidity(h)}, nil
}
